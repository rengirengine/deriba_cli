package assistant

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Ledger records the costs of the requests and enforces a monthly limit.
type Ledger struct {
	Directory string
	// LimitDollars is the limit per calendar month.
	LimitDollars float64
}

// ErrLimit is returned if the monthly limit is reached.
var ErrLimit = errors.New("the costs of your questions have reached your limit for this month. Increase the limit with `deriba llm limit DOLLARS`")

const microdollarsPerDollar = 1e6

func (ledger Ledger) path(now time.Time) string {
	return filepath.Join(ledger.Directory, "llm-costs-"+now.Format("2006-01")+".log")
}

// Check returns ErrLimit if the monthly limit is reached.
func (ledger Ledger) Check(now time.Time) error {
	dollars, err := ledger.Dollars(now)
	if err != nil {
		return err
	}
	if dollars >= ledger.LimitDollars {
		return ErrLimit
	}
	return nil
}

// Dollars returns the total costs of the month of now.
func (ledger Ledger) Dollars(now time.Time) (float64, error) {
	content, err := os.ReadFile(ledger.path(now))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("Deriba cannot read the costs of your questions: %w", err)
	}
	sum := 0.0
	for line := range strings.Lines(string(content)) {
		microdollars, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("the file %s with the costs of your questions is damaged (%w). "+
				"If you delete the file, Deriba counts the costs of this month from zero", ledger.path(now), err)
		}
		sum += float64(microdollars)
	}
	return sum / microdollarsPerDollar, nil
}

// Add records the cost of a request. Several processes can call it at the same time, because each call
// appends a complete line in one write.
func (ledger Ledger) Add(now time.Time, microdollars int64) error {
	err := os.MkdirAll(ledger.Directory, 0o700)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(ledger.path(now), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(strconv.FormatInt(microdollars, 10) + "\n")
	return errors.Join(err, file.Close())
}
