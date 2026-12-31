package provider

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
)

func init() {
	Register(Spec{
		Kind:  KindTeraBox,
		Label: "TeraBox",
		Description: "A TeraBox account, reached the way its own web page reaches it, with the " +
			"cookie of a browser that is signed in. TeraBox has no official API for this, so it " +
			"can stop working without notice: use it as one account among several, never as " +
			"one a file cannot be rebuilt without.",
		Order: 23,
		Fields: []FieldSpec{
			{
				Key:      "cookie",
				Label:    "Cookie (ndus)",
				Secret:   true,
				Required: true,
				Help: "Sign in at terabox.com, open the browser's developer tools → Application " +
					"(Storage in Firefox) → Cookies, and paste the value of the one named ndus. " +
					"It is the whole sign-in: signing out in that browser ends it here too.",
			},
			{
				Key:     "folder",
				Label:   "Folder",
				Default: "sand",
				Help:    "A folder in the account. SAND creates it if it is missing; blank means the root.",
			},
			{
				Key:      "site",
				Label:    "TeraBox address",
				Advanced: true,
				Default:  teraboxDefaultSite,
				Help: "Only if the account is served from another address, such as " +
					"https://www.1024terabox.com — the one the browser shows once signed in.",
			},
		},
	}, newTeraBoxProvider)
}

// teraboxProvider stores each part as a file in one TeraBox folder. TeraBox
// addresses files by path, so the object key is the file's name and nothing
// has to be remembered between calls but that the folder exists.
//
// What the service's answers can and cannot be trusted to mean shapes every
// method here (see terabox_api.go). The rule throughout: a path is reported
// absent only on the strength of a complete listing of the folder that does
// not contain it. The cheaper lookup by path is used to find things, never to
// conclude they are gone.
type teraboxProvider struct {
	base
	client *teraboxClient
	dir    string // absolute path of the folder parts live in; "/" is the root

	mu       sync.Mutex
	dirReady bool
}

func newTeraBoxProvider(cfg Config) (Provider, error) {
	cookie, err := teraboxCookie(cfg.Option("cookie"))
	if err != nil {
		return nil, fmt.Errorf("TeraBox: %w", err)
	}
	site, err := teraboxSite(cfg.Option("site"))
	if err != nil {
		return nil, fmt.Errorf("TeraBox: %w", err)
	}
	dir, err := teraboxDir(cfg.Option("folder"))
	if err != nil {
		return nil, fmt.Errorf("TeraBox: %w", err)
	}
	return &teraboxProvider{
		base:   base{cfg: cfg},
		client: newTeraboxClient(site, cookie),
		dir:    dir,
	}, nil
}

// teraboxDir turns the folder option into the absolute path parts are kept
// under. A folder may be nested; a segment that names the folder itself or
// its parent is refused, since the path would then not be the one written.
func teraboxDir(option string) (string, error) {
	trimmed := strings.Trim(strings.TrimSpace(option), "/")
	if trimmed == "" {
		return "/", nil
	}
	for _, segment := range strings.Split(trimmed, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", fmt.Errorf("%q is not a folder name", option)
		}
	}
	return "/" + trimmed, nil
}

func (p *teraboxProvider) pathOf(name string) string { return path.Join(p.dir, name) }

// ensureDir makes sure the folder parts live in exists, once per provider.
// The check and the creation happen under one lock, so the parts of one file
// arriving together create the folder once rather than racing to make three.
func (p *teraboxProvider) ensureDir(ctx context.Context) error {
	if p.dir == "/" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dirReady {
		return nil
	}

	// The common case is a folder that has been there since the account was
	// connected, and one lookup says so.
	if f, err := p.client.meta(ctx, p.dir); err == nil && f.Isdir == 1 {
		p.dirReady = true
		return nil
	}

	// Otherwise walk down from the root, making what is missing. Each level
	// is decided by a listing of its parent, which is the answer that can be
	// trusted to say a folder is not there.
	at := "/"
	for _, segment := range strings.Split(strings.TrimPrefix(p.dir, "/"), "/") {
		entries, err := p.client.list(ctx, at)
		if err != nil {
			return err
		}
		next := path.Join(at, segment)
		found := false
		for _, entry := range entries {
			if entry.name() != segment {
				continue
			}
			if entry.Isdir != 1 {
				return fmt.Errorf("terabox: %s is a file, so it cannot be the folder parts are kept in", next)
			}
			found = true
		}
		if !found {
			if err := p.client.mkdir(ctx, next); err != nil {
				return err
			}
		}
		at = next
	}
	p.dirReady = true
	return nil
}

// lookup finds the file a key is stored as, or answers ErrNotFound when a
// complete listing of the folder has no file of that name.
func (p *teraboxProvider) lookup(ctx context.Context, key string) (teraboxFile, error) {
	if err := p.ensureDir(ctx); err != nil {
		return teraboxFile{}, err
	}
	if f, err := p.client.meta(ctx, p.pathOf(key)); err == nil && f.Isdir == 0 {
		return f, nil
	}

	entries, err := p.client.list(ctx, p.dir)
	if err != nil {
		return teraboxFile{}, err
	}
	for _, entry := range entries {
		if entry.Isdir == 0 && entry.name() == key {
			return entry, nil
		}
	}
	return teraboxFile{}, ErrNotFound
}

// Put uploads the part, and if a part was already stored under the key,
// replaces it.
//
// TeraBox does not overwrite. A second upload under a name is filed under a
// name TeraBox makes up, beside the first. So the new part goes up first —
// a failed upload leaves the old one where it was — and only once it is
// stored is the old one deleted and the new one renamed into its place. A
// part under a key nothing was stored under costs none of that: the upload's
// own answer says it landed where it was sent.
func (p *teraboxProvider) Put(ctx context.Context, key string, data []byte) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	if err := p.ensureDir(ctx); err != nil {
		return err
	}

	landed, err := p.client.upload(ctx, p.dir, key, data)
	if err != nil {
		return err
	}
	if landed == key {
		return nil
	}

	if err := p.replace(ctx, key, landed, int64(len(data))); err != nil {
		// Best effort: the part is not stored under its key, and a stray file
		// under a made-up name is quota spent on something nothing will read.
		_ = p.client.remove(ctx, p.pathOf(landed))
		return fmt.Errorf("terabox upload: replacing the old copy: %w", err)
	}
	return nil
}

// replace puts the file TeraBox filed as landed where key's old copy is.
func (p *teraboxProvider) replace(ctx context.Context, key, landed string, size int64) error {
	if err := ValidateKey(landed); err != nil {
		return fmt.Errorf("TeraBox filed the part under an unusable name: %w", err)
	}
	if err := p.client.remove(ctx, p.pathOf(key)); err != nil {
		return err
	}
	if err := p.client.rename(ctx, p.pathOf(landed), key); err != nil {
		return err
	}

	// A rename onto a name that is somehow taken again is filed under yet
	// another one, and says nothing. So look.
	now, err := p.lookup(ctx, key)
	if err != nil {
		return fmt.Errorf("checking the part is under its key: %w", err)
	}
	if now.Size != size {
		return fmt.Errorf("the file under the key is %d bytes, and the part is %d", now.Size, size)
	}
	return nil
}

func (p *teraboxProvider) Get(ctx context.Context, key string) ([]byte, error) {
	if err := ValidateKey(key); err != nil {
		return nil, err
	}
	f, err := p.lookup(ctx, key)
	if err != nil {
		return nil, err
	}
	data, err := p.client.download(ctx, f)
	if err != nil {
		return nil, err
	}
	// A download host answers some failures with a page and a 200. The size
	// is the one thing known about the part without reading it.
	if int64(len(data)) != f.Size {
		return nil, fmt.Errorf("terabox download: got %d bytes of a %d-byte part", len(data), f.Size)
	}
	return data, nil
}

func (p *teraboxProvider) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	if err := ValidateKey(key); err != nil {
		return ObjectInfo{}, err
	}
	f, err := p.lookup(ctx, key)
	if err != nil {
		return ObjectInfo{}, err
	}
	return ObjectInfo{Key: key, Size: f.Size}, nil
}

// Delete removes the part. TeraBox moves it to the account's recycle bin,
// which it empties on its own schedule.
//
// A delete TeraBox refuses is reported as done only if the part turns out not
// to be there: what a delete of a missing path answers is not something this
// code can rely on, so the refusal is checked against the folder rather than
// read.
func (p *teraboxProvider) Delete(ctx context.Context, key string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	if err := p.ensureDir(ctx); err != nil {
		return err
	}
	removeErr := p.client.remove(ctx, p.pathOf(key))
	if removeErr == nil {
		return nil
	}
	if _, err := p.lookup(ctx, key); errors.Is(err, ErrNotFound) {
		return nil
	}
	return removeErr
}

func (p *teraboxProvider) List(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	if err := p.ensureDir(ctx); err != nil {
		return nil, err
	}
	entries, err := p.client.list(ctx, p.dir)
	if err != nil {
		return nil, err
	}
	var out []ObjectInfo
	for _, entry := range entries {
		if entry.Isdir != 0 || !strings.HasPrefix(entry.name(), prefix) {
			continue
		}
		out = append(out, ObjectInfo{Key: entry.name(), Size: entry.Size})
	}
	return out, nil
}

// Ping asks whether the cookie still signs anybody in.
func (p *teraboxProvider) Ping(ctx context.Context) error {
	if err := p.client.checkLogin(ctx); err != nil {
		return fmt.Errorf("cannot reach TeraBox: %w", err)
	}
	return nil
}

func (p *teraboxProvider) Usage(ctx context.Context) (Usage, error) {
	used, total, err := p.client.quota(ctx)
	if err != nil {
		return Usage{}, err
	}
	return Usage{Used: used, Total: total}, nil
}
