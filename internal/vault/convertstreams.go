package vault

// ConvertStreams reports whether films that arrive as transport streams are
// to be converted to Matroska on arrival. Off until somebody turns it on,
// and off while the vault is locked.
//
// The vault only keeps the answer. What it means — which arrivals count, and
// the converting itself — is the server's (internal/server/stream_mkv.go):
// it takes ffmpeg and a disk to spool on, which a vault does not have.
func (v *Vault) ConvertStreams() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.dataKey != nil && v.settings != nil && v.settings.ConvertStreams
}

// SetConvertStreams turns converting on arrival on or off.
func (v *Vault) SetConvertStreams(on bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	if v.settings == nil {
		v.settings = &vaultSettings{}
	}
	if v.settings.ConvertStreams == on {
		return nil
	}
	v.settings.ConvertStreams = on
	if err := v.persistLocked(); err != nil {
		v.settings.ConvertStreams = !on
		return err
	}
	return nil
}
