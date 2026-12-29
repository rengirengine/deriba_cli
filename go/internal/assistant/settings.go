package assistant

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Settings contains the API key of one service. The other key is empty.
type Settings struct {
	ClaudeKey           string  `json:"claude_key"`
	ChatGPTKey          string  `json:"chatgpt_key"`
	MonthlyLimitDollars float64 `json:"monthly_limit_dollars"`
}

// Key returns the API key, or an empty string if the user has not connected a service.
func (settings Settings) Key() string {
	return cmp.Or(settings.ClaudeKey, settings.ChatGPTKey)
}

// SetKey replaces the keys of both services. An empty key deletes them.
func (settings *Settings) SetKey(key string) {
	settings.ClaudeKey, settings.ChatGPTKey = "", ""
	if ServiceOf(key) == ServiceChatGPT {
		settings.ChatGPTKey = key
	} else {
		settings.ClaudeKey = key
	}
}

// StandardLimitDollars is sufficient for more than 100 answers.
const StandardLimitDollars = 5

// ErrSettings is returned if the file is damaged. The user must connect the service again.
var ErrSettings = errors.New("the file with your API key is damaged. Connect Claude or ChatGPT again with `deriba llm connect`")

// ReadSettings returns settings without an API key if the file does not exist or is damaged.
func ReadSettings(path string) (Settings, error) {
	settings := Settings{MonthlyLimitDollars: StandardLimitDollars}
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err == nil {
		err = json.Unmarshal(content, &settings)
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return Settings{}, fmt.Errorf("Deriba cannot read the file with your API key: %w", err)
	}
	if err != nil {
		// Do not return the error of the JSON package, because it can contain a part of the API key.
		return Settings{MonthlyLimitDollars: StandardLimitDollars}, ErrSettings
	}
	return settings, nil
}

// Write replaces the file, which only the user can read. The random name of the temporary file prevents other
// users from creating a readable file in advance.
func (settings Settings) Write(path string) error {
	content, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "llm-*.unfinished")
	if err != nil {
		return err
	}
	_, err = file.Write(append(content, '\n'))
	err = errors.Join(err, file.Sync(), file.Close())
	if err == nil {
		err = os.Rename(file.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}
