package agents

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	groupOfRoot = 0
	// groupOfAdministrators owns the programs of Homebrew. Its members can become root, so they are trusted.
	groupOfAdministrators = 80
	// mostLinks is the maximum number of symbolic links in a path.
	mostLinks = 32
)

// checkPath follows a path from the root and returns the path without symbolic links. It returns an error if
// another user could replace the file, a link or a folder in the path.
func checkPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("the path %q does not begin with a slash", path)
	}
	place, rest, links := "/", strings.Split(filepath.Clean(path), "/"), 0
	var places []string
	for len(rest) > 0 {
		next := filepath.Join(place, rest[0])
		rest = rest[1:]
		information, err := os.Lstat(next)
		if err != nil {
			return "", err
		}
		if canOthersChange(information) {
			return "", fmt.Errorf("other users of this Mac can change %s. Remove their permission to change it", next)
		}
		places = append(places, next)
		if information.Mode()&os.ModeSymlink == 0 {
			place = next
			continue
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		links++
		if links > mostLinks {
			return "", fmt.Errorf("the path %s contains more than %d symbolic links", path, mostLinks)
		}
		if filepath.IsAbs(target) {
			place = "/"
		}
		rest = append(strings.Split(filepath.Clean(target), "/"), rest...)
	}
	return place, checkAccessLists(path, places)
}

func canOthersChange(information os.FileInfo) bool {
	status, isSystem := information.Sys().(*syscall.Stat_t)
	if !isSystem || status.Uid != 0 && int(status.Uid) != os.Getuid() {
		return true
	}
	mode := information.Mode()
	if mode&os.ModeSymlink != 0 || mode.IsDir() && mode&os.ModeSticky != 0 {
		// Links have no permissions of their own. In a directory with the sticky bit, such as /tmp, users cannot
		// replace the files of other users.
		return false
	}
	isOfTrustedGroup := status.Gid == groupOfRoot || status.Gid == groupOfAdministrators
	return mode.Perm()&0o002 != 0 || mode.Perm()&0o020 != 0 && !isOfTrustedGroup
}

// CheckFolder returns an error if agents must not work in this folder.
func CheckFolder(folder string, home string) error {
	place, err := checkPath(folder)
	if err != nil {
		return err
	}
	information, err := os.Stat(place)
	if err != nil {
		return err
	}
	status, isSystem := information.Sys().(*syscall.Stat_t)
	switch {
	case !information.IsDir():
		return fmt.Errorf("%s is not a folder", folder)
	case place != folder:
		return fmt.Errorf("%s is only a link. Select the folder %s instead", folder, place)
	case !isSystem || int(status.Uid) != os.Getuid():
		return fmt.Errorf("the folder %s belongs to another user. Select one of your own folders", folder)
	case strings.Contains(folder, "/."), contains(filepath.Join(home, "Library"), folder):
		return fmt.Errorf("the folder %s contains settings of programs and possibly passwords. Select another folder", folder)
	case contains(folder, home):
		return fmt.Errorf("the folder %s contains your whole home folder. Select a folder inside your home folder", folder)
	}
	return nil
}

// contains returns true if inner is the folder outer or is inside it. It compares files instead of names,
// because the file system of most Macs is not case-sensitive.
func contains(outer string, inner string) bool {
	folder, err := os.Stat(outer)
	if err != nil {
		return false
	}
	for {
		information, err := os.Stat(inner)
		if err == nil && os.SameFile(folder, information) {
			return true
		}
		if inner == filepath.Dir(inner) {
			return false
		}
		inner = filepath.Dir(inner)
	}
}

// FindPrograms returns the path of each agent that is in one of these directories. It does not resolve
// symbolic links, because an update of the agent changes their targets.
func FindPrograms(directories []string) map[Name]string {
	programs := map[Name]string{}
	for _, name := range Names() {
		for _, directory := range directories {
			path := filepath.Join(directory, string(name))
			information, err := os.Stat(path)
			isProgram := err == nil && information.Mode().IsRegular() && information.Mode().Perm()&0o111 != 0
			if filepath.IsAbs(path) && isProgram {
				programs[name] = path
				break
			}
		}
	}
	return programs
}
