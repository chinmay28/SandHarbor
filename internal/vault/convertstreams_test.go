package vault

import (
	"errors"
	"testing"
)

func TestConvertStreamsStartsOffAndPersists(t *testing.T) {
	v, _ := newTestVault(t, 2)

	if v.ConvertStreams() {
		t.Fatal("a fresh vault converts streams")
	}
	if err := v.SetConvertStreams(true); err != nil {
		t.Fatalf("SetConvertStreams: %v", err)
	}
	if !v.ConvertStreams() {
		t.Error("turned on, it is off")
	}

	// Survives a lock and an unlock; a locked vault converts nothing and
	// cannot be told to.
	v.Lock()
	if v.ConvertStreams() {
		t.Error("a locked vault still says it converts streams")
	}
	if err := v.SetConvertStreams(false); !errors.Is(err, ErrLocked) {
		t.Errorf("set while locked: %v, want ErrLocked", err)
	}
	if err := v.Unlock(testPassword); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if !v.ConvertStreams() {
		t.Error("after unlock it is off, want it as it was left")
	}

	if err := v.SetConvertStreams(false); err != nil {
		t.Fatalf("SetConvertStreams: %v", err)
	}
	v.Lock()
	if err := v.Unlock(testPassword); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if v.ConvertStreams() {
		t.Error("turned off, it came back on")
	}
}
