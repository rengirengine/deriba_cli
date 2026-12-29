package assistant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deriba/internal/repair"
)

// writeProgram writes a shell script that replaces the program for the model.
func writeProgram(t *testing.T, script string) (path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "model")
	err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTheModelOfAppleGetsAShortQuestion(t *testing.T) {
	question := filepath.Join(t.TempDir(), "question.json")
	apple := Apple{Program: writeProgram(t, `cat > '`+question+`'
echo '{"answer":"[VPN 1] is slow.","action":"repair","repair":"restart_wifi"}'`)}
	choice, err := apple.Recommend(context.Background(), exampleRequest())
	if err != nil || choice.Answer != "Acme Berlin is slow." || choice.Repair != repair.RestartWiFi || choice.Source != SourceApple {
		t.Errorf("%+v, %v", choice, err)
	}
	content, err := os.ReadFile(question)
	if err != nil || strings.Contains(string(content), "Acme") {
		t.Errorf("unexpected question: %s, %v", content, err)
	}
	if !strings.Contains(string(content), `"actions":["none","repair"]`) || !strings.Contains(string(content), `"repairs":["none","restart_wifi"]`) {
		t.Errorf("the model can choose something else: %s", content)
	}
}

func TestAMacWithoutTheModel(t *testing.T) {
	apple := Apple{Program: writeProgram(t, "cat > /dev/null; echo 'Apple Intelligence is turned off' >&2; exit 1")}
	_, err := apple.Recommend(context.Background(), exampleRequest())
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "turned off") {
		t.Errorf("unexpected error: %v", err)
	}
	apple = Apple{Program: writeProgram(t, "cat > /dev/null; echo 'Restart your router'")}
	_, err = apple.Recommend(context.Background(), exampleRequest())
	if !errors.Is(err, ErrBroken) {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestTheModelOfAppleGetsASecondTry(t *testing.T) {
	directory := t.TempDir()
	// The first call fails, and the second one succeeds.
	apple := Apple{Program: writeProgram(t, `cd '`+directory+`'
cat > question.json
if [ ! -e first.json ]; then mv question.json first.json; echo 'the text is too long' >&2; exit 2; fi
echo '{"answer":"Your Wi-Fi is weak.","action":"none","repair":"none"}'`)}
	choice, err := apple.Recommend(context.Background(), exampleRequest())
	if err != nil || choice.Answer != "Your Wi-Fi is weak." {
		t.Errorf("%+v, %v", choice, err)
	}
	content, err := os.ReadFile(filepath.Join(directory, "question.json"))
	if err != nil || !strings.Contains(string(content), "Answer again.") {
		t.Errorf("unexpected question: %s, %v", content, err)
	}

	// This failure must not be reported as a missing model.
	apple = Apple{Program: writeProgram(t, "cat > /dev/null; echo 'the text is too long' >&2; exit 2")}
	_, err = apple.Recommend(context.Background(), exampleRequest())
	if !errors.Is(err, ErrBroken) || errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "too long") {
		t.Errorf("unexpected error: %v", err)
	}
}
