package agents

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAnAccessControlListCanLetOthersChangeAProgram(t *testing.T) {
	directory := filepath.Join(realDirectory(t), "bin")
	program := filepath.Join(directory, "claude")
	err := errors.Join(os.Mkdir(directory, 0o755), os.WriteFile(program, nil, 0o755))
	if err != nil {
		t.Fatal(err)
	}
	permission := Permission{Programs: map[Name]string{Claude: program}}
	for _, test := range []struct {
		entry, path string
		isSafe      bool
	}{
		{"everyone deny delete", directory, true},
		{"everyone allow list,search,readattr", directory, true},
		{"everyone allow add_file,delete_child", directory, false},
		{"group:staff allow read,write,append", program, false},
		{"group:staff allow writesecurity", program, false},
	} {
		output, err := exec.Command("/bin/chmod", "+a", test.entry, test.path).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		if isSafe := len(permission.Installed()) == 1; isSafe != test.isSafe {
			t.Errorf("with the entry %q, the program can run: %v", test.entry, isSafe)
		}
		output, err = exec.Command("/bin/chmod", "-N", test.path).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
}
