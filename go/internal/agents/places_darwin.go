package agents

import (
	"fmt"
	"os/exec"
	"regexp"
)

var entryThatAllowsChanges = regexp.MustCompile(`(?m)^ \d+: .* allow .*\b(?:write|append|add_file|add_subdirectory|delete|delete_child|writesecurity|chown)\b`)

// checkAccessLists returns an error if an access control list allows changes to one of the places in the
// path. Shared folders have such lists, which the file mode does not show.
func checkAccessLists(path string, places []string) error {
	output, err := exec.Command("/bin/ls", append([]string{"-lde"}, places...)...).Output()
	if err != nil {
		return fmt.Errorf("Deriba cannot read the access control lists along the path %s: %w", path, err)
	}
	if entryThatAllowsChanges.Match(output) {
		return fmt.Errorf("an access control list along the path %s allows other users to change files. Remove this permission", path)
	}
	return nil
}
