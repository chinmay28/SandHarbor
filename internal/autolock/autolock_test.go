package autolock

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestValidateAcceptsNothingChosenAndTheWholeRange(t *testing.T) {
	for _, c := range []Config{{}, Of(Min), Of(30 * time.Minute), Of(Max)} {
		if err := c.Validate(); err != nil {
			t.Errorf("%+v refused: %v", c, err)
		}
	}
}

func TestValidateRefusesOutsideOneMinuteToOneDay(t *testing.T) {
	for _, seconds := range []int64{-60, 1, 59, 86401, 30 * 86400, math.MaxInt64} {
		err := Config{IdleTimeoutSeconds: seconds}.Validate()
		var rangeErr *RangeError
		if !errors.As(err, &rangeErr) {
			t.Errorf("%d seconds: got %v, want a RangeError", seconds, err)
			continue
		}
		if rangeErr.Seconds != seconds {
			t.Errorf("RangeError names %d seconds, want %d", rangeErr.Seconds, seconds)
		}
	}
}

func TestIdleTimeoutReportsWhetherOneWasChosen(t *testing.T) {
	if d, ok := (Config{}).IdleTimeout(); ok || d != 0 {
		t.Errorf("zero Config chose %v, %v", d, ok)
	}
	if d, ok := Of(90 * time.Minute).IdleTimeout(); !ok || d != 90*time.Minute {
		t.Errorf("Of(90m) reads back as %v, %v", d, ok)
	}
}

func TestPathForSitsBesideTheVault(t *testing.T) {
	got := PathFor(filepath.Join("data", "vault.sand"))
	if want := filepath.Join("data", FileName); got != want {
		t.Errorf("PathFor = %q, want %q", got, want)
	}
}

func TestLoadOfAMissingFileIsNothingChosen(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), FileName))
	if err != nil || c != (Config{}) {
		t.Errorf("Load = %+v, %v", c, err)
	}
}

func TestSaveThenLoadRoundTrips(t *testing.T) {
	// A directory that does not exist yet: Save makes it.
	path := filepath.Join(t.TempDir(), "sub", FileName)
	want := Of(4 * time.Hour)
	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil || got != want {
		t.Errorf("Load = %+v, %v; want %+v", got, err, want)
	}

	// Saving nothing chosen clears it, and leaves no temporary file behind.
	if err := Save(path, Config{}); err != nil {
		t.Fatalf("Save of nothing: %v", err)
	}
	if got, err := Load(path); err != nil || got != (Config{}) {
		t.Errorf("after clearing, Load = %+v, %v", got, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("%d files beside the vault, want only %s", len(entries), FileName)
	}
}

func TestSaveRefusesOutOfRangeAndLeavesTheFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	if err := Save(path, Of(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Of(25*time.Hour)); err == nil {
		t.Fatal("25 hours was saved")
	}
	if got, _ := Load(path); got != Of(time.Hour) {
		t.Errorf("the refused save changed the file to %+v", got)
	}
}

func TestLoadRefusesAHandEditOutOfRangeOrBroken(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"too-long.json": `{"idle_timeout_seconds": 2592000}`,
		"broken.json":   `{"idle_timeout_seconds": `,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("%s loaded without error", name)
		}
	}
}
