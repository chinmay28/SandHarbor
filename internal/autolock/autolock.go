// Package autolock is the idle timeout somebody chose on the settings page:
// what it may be, and where it is kept.
//
// The server locks the vault once it has gone unused for the idle timeout.
// That timeout comes from `sand serve --idle-timeout` unless one is chosen
// here, in which case the choice wins, and removing the choice goes back to
// the flag. This package holds only the choice: its range, and the file. What
// counts as use, and the locking itself, are the server's.
package autolock

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// Min is the shortest timeout that can be chosen. The server looks for
	// an idle vault once a minute, so nothing shorter would mean anything.
	Min = time.Minute
	// Max is the longest: one day. A vault meant to stay open longer than
	// that is a decision about the server, made where the server is started
	// (--idle-timeout), not one click on a page.
	Max = 24 * time.Hour
)

// FileName is what the choice is called, beside the vault it serves.
//
// Beside the vault rather than inside it, as machine.json is and for the same
// reason: how long this box may be left unattended is about the box, and a
// vault restored somewhere else should not bring the answer with it.
const FileName = "autolock.json"

// Config is the stored choice. The zero Config means nothing was chosen.
type Config struct {
	// IdleTimeoutSeconds is the chosen timeout in whole seconds, or zero
	// for none.
	IdleTimeoutSeconds int64 `json:"idle_timeout_seconds,omitempty"`
}

// Of is the Config that chooses d.
func Of(d time.Duration) Config {
	return Config{IdleTimeoutSeconds: int64(d / time.Second)}
}

// IdleTimeout is the chosen timeout, and whether there is one.
func (c Config) IdleTimeout() (time.Duration, bool) {
	if c.IdleTimeoutSeconds == 0 {
		return 0, false
	}
	return time.Duration(c.IdleTimeoutSeconds) * time.Second, true
}

// Validate reports whether the Config can be used: nothing chosen, or a
// timeout from Min to Max. The error is a *RangeError.
func (c Config) Validate() error {
	if c.IdleTimeoutSeconds == 0 {
		return nil
	}
	// Compared in seconds, so a number too large for a Duration is refused
	// rather than wrapped into one that passes.
	if c.IdleTimeoutSeconds < int64(Min/time.Second) || c.IdleTimeoutSeconds > int64(Max/time.Second) {
		return &RangeError{Seconds: c.IdleTimeoutSeconds}
	}
	return nil
}

// RangeError is a timeout outside Min to Max.
type RangeError struct {
	Seconds int64
}

func (e *RangeError) Error() string {
	return fmt.Sprintf("the auto-lock timeout must be between 1 minute and 1 day (got %d seconds)", e.Seconds)
}

// PathFor is where the choice for a vault at vaultPath lives.
func PathFor(vaultPath string) string {
	return filepath.Join(filepath.Dir(vaultPath), FileName)
}

// Load reads a Config, with a missing file reading as the zero Config. A file
// that is present but unreadable or out of range is an error: the caller
// decides what to run on instead, and can say why.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("reading %s: %w", path, err)
	}
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("reading %s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("reading %s: %w", path, err)
	}
	return c, nil
}

// Save writes a Config atomically: to a temporary file beside the target,
// then renamed over it, so a crash mid-write leaves the old file rather than
// half of the new one. A Config that does not validate is not written.
func Save(path string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".autolock-*.json")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	cleanup := func() { os.Remove(tmp.Name()) }
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		cleanup()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		cleanup()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}
