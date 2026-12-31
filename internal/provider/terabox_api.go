package provider

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rc4"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The TeraBox wire client.
//
// TeraBox publishes no API an ordinary account can use. What is spoken here is
// the one its own web page speaks: JSON endpoints under /api/ on the site,
// authorised by the browser's session cookie, with a page token ("jsToken")
// scraped from the home page riding on every query string. It is the same
// protocol the open-source clients for TeraBox use, and it is nobody's
// contract: TeraBox can change it without notice. Everything in this file is
// therefore written to fail loudly rather than guess — an answer that does not
// have the shape expected is an error, never a success.
//
// The client knows nothing about parts or keys. It is a small set of calls on
// paths in somebody's TeraBox; terabox.go builds the object store on top.

const (
	// teraboxDefaultSite is where the API lives for most accounts. Some
	// regions are served from another address, which is what the site option
	// is for.
	teraboxDefaultSite = "https://www.terabox.com"

	// teraboxUserAgent is the desktop client's. The download hosts refuse a
	// request that does not look like one of TeraBox's own programs.
	teraboxUserAgent = "terabox;1.37.0.7;PC;PC-Windows;10.0.22631;WindowsTeraBox"

	// teraboxChunkSize is the size an upload is cut into. It is the service's
	// figure, not a preference: each piece is posted on its own and named by
	// its MD5 when the file is assembled.
	teraboxChunkSize = 4 << 20

	// teraboxPageSize is how many entries a listing is asked for at a time.
	// It is the web page's own figure. A larger one would be fewer requests,
	// but a service that quietly capped it would hand back short pages that
	// cannot be told from the last one — and a listing that stops early is
	// one the vault reads as lost parts.
	teraboxPageSize = 100

	// teraboxDefaultRegion is the region prefix assumed until the service
	// names another. It only decides which host is asked where uploads go.
	teraboxDefaultRegion = "jp"
)

// The answers that mean something other than "this request failed".
const (
	teraboxErrnoMoved     = -6      // not signed in — or, with a Url-Domain-Prefix header, ask another host
	teraboxErrnoRegion    = 9000    // the service is not offered where this machine is
	teraboxErrnoToken     = 4000023 // the page token is missing or stale
	teraboxErrnoTokenAlso = 450016  // the same, from the newer endpoints
)

// teraboxError is a request TeraBox answered and refused.
type teraboxError struct {
	op    string
	errno int64
	body  string
}

func (e *teraboxError) Error() string {
	switch e.errno {
	case teraboxErrnoMoved:
		return fmt.Sprintf("%s: TeraBox does not accept the cookie (errno %d) — sign in to TeraBox in a browser again and paste the new ndus cookie", e.op, e.errno)
	case teraboxErrnoRegion:
		return fmt.Sprintf("%s: TeraBox is not offered in the region this machine connects from (errno %d)", e.op, e.errno)
	}
	if e.body == "" {
		return fmt.Sprintf("%s: TeraBox answered errno %d", e.op, e.errno)
	}
	return fmt.Sprintf("%s: TeraBox answered errno %d: %s", e.op, e.errno, e.body)
}

// teraboxFile is one entry of a folder, as much of it as is read.
type teraboxFile struct {
	FsID           json.Number `json:"fs_id"`
	Path           string      `json:"path"`
	ServerFilename string      `json:"server_filename"`
	Size           int64       `json:"size"`
	Isdir          int         `json:"isdir"`

	// Dlink is an address the file's bytes can be fetched from. Only a
	// metadata lookup that asked for one carries it.
	Dlink string `json:"dlink"`

	// Errno is this entry's own verdict in an answer that covers several.
	Errno int64 `json:"errno"`
}

// name is the entry's file name, taken from the path when the service left
// the name itself out.
func (f teraboxFile) name() string {
	if f.ServerFilename != "" {
		return f.ServerFilename
	}
	if f.Path == "" {
		return ""
	}
	return path.Base(f.Path)
}

// teraboxClient speaks to one account. It is safe for concurrent use: the
// session it accumulates — which host answers, the page token, where uploads
// go — sits behind one lock, and no request is made while holding it except
// the fetch of a new page token, which every waiting caller needs anyway.
type teraboxClient struct {
	cookie string

	mu         sync.Mutex
	site       string // scheme://host of the API, no trailing slash
	region     string
	jsToken    string
	uploadBase string // scheme://host uploads are posted to, once located

	// locateBase overrides the host asked where uploads go. Empty outside
	// tests, where it is derived from the site and region.
	locateBase string
}

func newTeraboxClient(site, cookie string) *teraboxClient {
	return &teraboxClient{cookie: cookie, site: site, region: teraboxDefaultRegion}
}

// teraboxCookie reads what somebody pasted into the cookie field and answers
// the Cookie header to send. The field takes either the value of the ndus
// cookie on its own or a whole cookie string copied out of a browser; only
// ndus is kept, since it is the one that signs requests in and there is no
// reason to store the rest.
func teraboxCookie(pasted string) (string, error) {
	text := strings.TrimSpace(pasted)
	if len(text) >= 7 && strings.EqualFold(text[:7], "cookie:") {
		text = strings.TrimSpace(text[7:])
	}
	if text == "" {
		return "", errors.New("the TeraBox cookie is empty")
	}

	value := text
	if strings.ContainsAny(text, "=;") {
		value = ""
		for _, pair := range strings.Split(text, ";") {
			name, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if ok && strings.TrimSpace(name) == "ndus" {
				value = strings.TrimSpace(v)
			}
		}
		if value == "" {
			return "", errors.New("there is no ndus cookie in what was pasted — it is the one TeraBox signs a browser in with")
		}
	}

	for _, c := range value {
		// The value goes into a header verbatim, so anything that could end
		// the header or start another cookie is refused rather than sent.
		if c <= ' ' || c == ';' || c == ',' || c == '"' || c == '\\' || c >= 0x7f {
			return "", errors.New("the ndus cookie has a character in it no cookie can hold — copy the value alone")
		}
	}
	return "ndus=" + value + "; lang=en", nil
}

// teraboxSite reads the site option: the address the API is asked at. Only
// https is accepted, since the cookie rides on every request to it; plain http
// is allowed to this machine alone, which is what a test server is.
func teraboxSite(option string) (string, error) {
	text := strings.TrimSpace(option)
	if text == "" {
		return teraboxDefaultSite, nil
	}
	u, err := url.Parse(text)
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%q is not a TeraBox address — write it like %s", option, teraboxDefaultSite)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if ip := net.ParseIP(u.Hostname()); (ip == nil || !ip.IsLoopback()) && u.Hostname() != "localhost" {
			return "", fmt.Errorf("%q is not https — the TeraBox cookie would cross the network in the clear", option)
		}
	default:
		return "", fmt.Errorf("%q is not a TeraBox address — write it like %s", option, teraboxDefaultSite)
	}
	return u.Scheme + "://" + u.Host, nil
}

// teraboxDomain is the part of a host every TeraBox host of one deployment
// shares: www.terabox.com and jp-data.terabox.com are both terabox.com. A
// host too short to have a label to drop, or an IP address, is its own
// domain.
func teraboxDomain(host string) string {
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	if net.ParseIP(name) != nil {
		return host
	}
	labels := strings.Split(name, ".")
	if len(labels) < 3 {
		return host
	}
	rest := strings.Join(labels[1:], ".")
	if name != host { // keep the port
		return rest + host[len(name):]
	}
	return rest
}

var teraboxLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// teraboxRegionHost builds the address of one of a deployment's hosts from
// the site: label "jp" on https://www.terabox.com is https://jp.terabox.com.
// The label comes from the service, and is spliced into a host the cookie is
// then sent to, so anything that is not a plain DNS label is refused.
func teraboxRegionHost(site, label string) (string, error) {
	if !teraboxLabel.MatchString(label) {
		return "", fmt.Errorf("terabox: %q is not a host label", label)
	}
	u, err := url.Parse(site)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("terabox: %q is not a site address", site)
	}
	return u.Scheme + "://" + label + "." + teraboxDomain(u.Host), nil
}

// teraboxSign is the signature a download is asked for with: the two strings
// the service hands out, one enciphered under the other with RC4. It hides
// nothing — both halves arrive in the same answer — it is only what the
// endpoint checks.
func teraboxSign(key, text string) (string, error) {
	cipher, err := rc4.NewCipher([]byte(key))
	if err != nil {
		return "", fmt.Errorf("terabox: the download signature key is unusable: %w", err)
	}
	out := make([]byte, len(text))
	cipher.XORKeyStream(out, []byte(text))
	return base64.StdEncoding.EncodeToString(out), nil
}

// teraboxEncode is url.Values.Encode with a space written %20 rather than +,
// which is how the service's own page writes one and the only spelling its
// path parameters are known to read.
func teraboxEncode(values url.Values) string {
	return strings.ReplaceAll(values.Encode(), "+", "%20")
}

// session answers the host to ask and the page token to send.
func (c *teraboxClient) session() (site, token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.site, c.jsToken
}

// teraboxCall is one request to the API.
type teraboxCall struct {
	op     string
	method string
	route  string

	// base, when set, is the scheme://host to send to instead of the site —
	// an upload host.
	base string

	query url.Values

	// form is sent as the body, url-encoded. file, when set, is sent instead
	// as the one part of a multipart form.
	form url.Values
	file []byte
}

// request builds the HTTP request for one attempt. Bodies are built from
// byte slices, so the retry in doWithRetry can rewind them.
func (c *teraboxClient) request(ctx context.Context, call teraboxCall, site, token string) (*http.Request, error) {
	query := url.Values{}
	for k, v := range call.query {
		query[k] = v
	}
	query.Set("app_id", "250528")
	query.Set("web", "1")
	query.Set("channel", "dubox")
	query.Set("clienttype", "0")
	query.Set("jsToken", token)

	origin := site
	if call.base != "" {
		origin = call.base
	}
	target := origin + call.route + "?" + teraboxEncode(query)

	var body io.Reader
	contentType := ""
	switch {
	case call.file != nil:
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, err := mw.CreateFormFile("file", "blob")
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(call.file); err != nil {
			return nil, err
		}
		if err := mw.Close(); err != nil {
			return nil, err
		}
		body, contentType = bytes.NewReader(buf.Bytes()), mw.FormDataContentType()
	case call.form != nil:
		body, contentType = strings.NewReader(teraboxEncode(call.form)), "application/x-www-form-urlencoded"
	}

	req, err := http.NewRequestWithContext(ctx, call.method, target, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Cookie", c.cookie)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", site)
	req.Header.Set("User-Agent", teraboxUserAgent)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	return req, nil
}

// teraboxNumber reads an error code that may arrive as a number or as a
// number in quotes, and is zero when absent.
func teraboxNumber(n json.Number) (int64, error) {
	if n == "" {
		return 0, nil
	}
	return strconv.ParseInt(n.String(), 10, 64)
}

// call sends a request and decodes its answer into out, when out is not nil.
//
// Every answer is JSON carrying its own verdict, apart from the HTTP status:
// errno on the site's endpoints, error_code on the upload hosts'. Anything but
// zero is an error. Two verdicts are acted on first, once each: a stale page
// token is replaced and the request sent again, and an answer naming another
// host moves the session there.
func (c *teraboxClient) call(ctx context.Context, call teraboxCall, out any) error {
	tokenRenewed, moved := false, false
	for {
		site, token := c.session()
		req, err := c.request(ctx, call, site, token)
		if err != nil {
			return fmt.Errorf("%s: %w", call.op, err)
		}
		resp, _, err := doWithRetry(ctx, req)
		if err != nil {
			return fmt.Errorf("%s: %w", call.op, err)
		}
		if !isSuccess(resp.StatusCode) {
			err := httpError(call.op, resp)
			drainAndClose(resp)
			return err
		}
		raw, err := readAllBody(resp)
		header := resp.Header
		drainAndClose(resp)
		if err != nil {
			return fmt.Errorf("%s: %w", call.op, err)
		}

		var verdict struct {
			Errno     json.Number `json:"errno"`
			ErrorCode json.Number `json:"error_code"`
		}
		if err := json.Unmarshal(raw, &verdict); err != nil {
			return fmt.Errorf("%s: TeraBox did not answer in JSON: %s", call.op, teraboxSnippet(raw))
		}
		errno, err := teraboxNumber(verdict.Errno)
		if err != nil {
			return fmt.Errorf("%s: unreadable errno in TeraBox's answer: %s", call.op, teraboxSnippet(raw))
		}
		if errno == 0 {
			if errno, err = teraboxNumber(verdict.ErrorCode); err != nil {
				return fmt.Errorf("%s: unreadable error code in TeraBox's answer: %s", call.op, teraboxSnippet(raw))
			}
		}

		switch {
		case (errno == teraboxErrnoToken || errno == teraboxErrnoTokenAlso) && !tokenRenewed:
			tokenRenewed = true
			if err := c.renewToken(ctx, token); err != nil {
				return fmt.Errorf("%s: %w", call.op, err)
			}
			continue
		case errno == teraboxErrnoMoved && !moved && call.base == "":
			if c.moveTo(site, header.Get("Url-Domain-Prefix")) {
				moved = true
				continue
			}
		}
		if errno != 0 {
			return &teraboxError{op: call.op, errno: errno, body: teraboxSnippet(raw)}
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%s: parsing TeraBox's answer: %w", call.op, err)
		}
		return nil
	}
}

func teraboxSnippet(raw []byte) string {
	if len(raw) > 300 {
		raw = raw[:300]
	}
	return terseBody(string(raw))
}

// moveTo points the session at the host the service named, and reports
// whether there was one to move to. from is the site the refused request
// went to: if another caller has moved the session since, that is the move.
func (c *teraboxClient) moveTo(from, label string) bool {
	if label == "" {
		return false
	}
	next, err := teraboxRegionHost(from, label)
	if err != nil {
		return false
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.site != from {
		return true
	}
	if next == from {
		return false
	}
	c.site, c.region = next, label
	c.uploadBase = "" // the upload host is the region's
	return true
}

// The page token sits in the home page's script, percent-encoded, as the
// argument of a call: fn("<token>").
var teraboxTokenInPage = regexp.MustCompile(`fn%28%22([^%"'<>\s]+)%22%29`)

// renewToken fetches a page token from the home page. stale is the token the
// refused request carried: when the session already holds a different one,
// another caller has fetched it and there is nothing to do.
func (c *teraboxClient) renewToken(ctx context.Context, stale string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.jsToken != stale {
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.site+"/", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Cookie", c.cookie)
	req.Header.Set("User-Agent", teraboxUserAgent)
	resp, _, err := doWithRetry(ctx, req)
	if err != nil {
		return fmt.Errorf("fetching TeraBox's page token: %w", err)
	}
	defer drainAndClose(resp)
	if !isSuccess(resp.StatusCode) {
		return httpError("fetching TeraBox's page token", resp)
	}
	page, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("fetching TeraBox's page token: %w", err)
	}
	found := teraboxTokenInPage.FindSubmatch(page)
	if found == nil {
		return errors.New("TeraBox's page carries no token — the cookie may have expired, or the page has changed and this backend needs updating")
	}
	c.jsToken = string(found[1])
	return nil
}

// checkLogin asks whether the cookie signs anybody in.
func (c *teraboxClient) checkLogin(ctx context.Context) error {
	return c.call(ctx, teraboxCall{op: "terabox sign-in check", method: http.MethodGet, route: "/api/check/login"}, nil)
}

// quota answers how much the account holds and how much it may.
func (c *teraboxClient) quota(ctx context.Context) (used, total int64, err error) {
	var answer struct {
		Total int64 `json:"total"`
		Used  int64 `json:"used"`
	}
	err = c.call(ctx, teraboxCall{
		op: "terabox quota", method: http.MethodGet, route: "/api/quota",
		query: url.Values{"checkexpire": {"1"}, "checkfree": {"1"}},
	}, &answer)
	return answer.Used, answer.Total, err
}

// list answers every entry directly inside dir, or an error: never part of a
// listing. Pages are asked for until one comes back empty, and a page that
// adds nothing to the ones before it is an error — it means the paging is not
// doing what this code takes it to, and what follows it cannot be trusted to
// be the rest.
func (c *teraboxClient) list(ctx context.Context, dir string) ([]teraboxFile, error) {
	var out []teraboxFile
	seen := map[string]bool{}
	for page := 1; ; page++ {
		var answer struct {
			List []teraboxFile `json:"list"`
		}
		err := c.call(ctx, teraboxCall{
			op: "terabox list", method: http.MethodGet, route: "/api/list",
			query: url.Values{
				"dir":  {dir},
				"page": {strconv.Itoa(page)},
				"num":  {strconv.Itoa(teraboxPageSize)},
			},
		}, &answer)
		if err != nil {
			return nil, err
		}
		if len(answer.List) == 0 {
			return out, nil
		}

		added := 0
		for _, f := range answer.List {
			id := f.FsID.String()
			if id == "" || f.name() == "" {
				return nil, fmt.Errorf("terabox list: an entry of %s has no name or no ID", dir)
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, f)
			added++
		}
		if added == 0 {
			return nil, fmt.Errorf("terabox list: page %d of %s repeats entries already listed", page, dir)
		}
	}
}

// meta looks one path up, asking for a download address along with it. It
// answers an error for anything short of a clear description of that path —
// including a path that is not there, which this endpoint does not report in
// a way that can be told from other failures. A caller that needs to know a
// path is absent asks list.
func (c *teraboxClient) meta(ctx context.Context, target string) (teraboxFile, error) {
	targets, err := json.Marshal([]string{target})
	if err != nil {
		return teraboxFile{}, err
	}
	var answer struct {
		Info []teraboxFile `json:"info"`
	}
	err = c.call(ctx, teraboxCall{
		op: "terabox lookup", method: http.MethodGet, route: "/api/filemetas",
		query: url.Values{"target": {string(targets)}, "dlink": {"1"}, "origin": {"dlna"}},
	}, &answer)
	if err != nil {
		return teraboxFile{}, err
	}
	if len(answer.Info) != 1 {
		return teraboxFile{}, fmt.Errorf("terabox lookup: %d entries for one path", len(answer.Info))
	}
	f := answer.Info[0]
	switch {
	case f.Errno != 0:
		return teraboxFile{}, &teraboxError{op: "terabox lookup", errno: f.Errno}
	case f.Path != target:
		return teraboxFile{}, fmt.Errorf("terabox lookup: asked about %s and was told about %q", target, f.Path)
	case f.FsID.String() == "":
		return teraboxFile{}, fmt.Errorf("terabox lookup: %s has no ID", target)
	}
	return f, nil
}

// teraboxCreated is what the service says of a file or folder it has made.
type teraboxCreated struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// mkdir makes a folder. The service files a new entry under another name when
// the one asked for is taken, so the answer is checked: a folder made anywhere
// but where it was asked for is an error.
func (c *teraboxClient) mkdir(ctx context.Context, dir string) error {
	var made teraboxCreated
	err := c.call(ctx, teraboxCall{
		op: "terabox create folder", method: http.MethodPost, route: "/api/create",
		query: url.Values{"a": {"commit"}},
		form:  url.Values{"path": {dir}, "isdir": {"1"}, "block_list": {"[]"}},
	}, &made)
	if err != nil {
		return err
	}
	if made.Path != dir {
		return fmt.Errorf("terabox create folder: asked for %s and TeraBox made %q", dir, made.Path)
	}
	return nil
}

// The block list an upload is opened with. The service takes a placeholder
// here and the real one when the file is assembled, which is how its own
// clients behave and so the only sequence known to work.
const (
	teraboxOpenOneBlock  = `["5910a591dd8fc18c32a8f3df4fdc1761"]`
	teraboxOpenTwoBlocks = `["5910a591dd8fc18c32a8f3df4fdc1761","a5fc157d78e6ad1c7e114b056c92821e"]`
)

// upload stores data as a file called name in dir and answers the name the
// service filed it under.
//
// That is name unless dir already held an entry called name: the service does
// not overwrite, it files the newcomer under a name of its own choosing and
// leaves the old entry alone. The caller decides what to do about that; this
// only reports it. An answer that does not say where the file went is an
// error, since the caller could not then tell the two cases apart.
func (c *teraboxClient) upload(ctx context.Context, dir, name string, data []byte) (landed string, err error) {
	target := path.Join(dir, name)
	base, err := c.locateUpload(ctx)
	if err != nil {
		return "", err
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)

	opening := teraboxOpenOneBlock
	if len(data) > teraboxChunkSize {
		opening = teraboxOpenTwoBlocks
	}
	var opened struct {
		UploadID   string `json:"uploadid"`
		ReturnType int    `json:"return_type"`
	}
	err = c.call(ctx, teraboxCall{
		op: "terabox upload", method: http.MethodPost, route: "/api/precreate",
		form: url.Values{
			"path":                  {target},
			"autoinit":              {"1"},
			"target_path":           {dir},
			"block_list":            {opening},
			"local_mtime":           {now},
			"file_limit_switch_v34": {"true"},
		},
	}, &opened)
	if err != nil {
		return "", err
	}
	if opened.ReturnType == 2 {
		// "Already have it": the service claims to hold these bytes and to
		// need none sent. Nothing was offered that it could have matched, so
		// whatever it made is not known to be this part.
		return "", errors.New("terabox upload: TeraBox said the file needed no upload, which cannot be true of a part")
	}
	if opened.UploadID == "" {
		return "", errors.New("terabox upload: the upload was not opened")
	}

	count := (len(data) + teraboxChunkSize - 1) / teraboxChunkSize
	blocks := make([]string, 0, count)
	for seq := 0; seq < count; seq++ {
		chunk := data[seq*teraboxChunkSize : min((seq+1)*teraboxChunkSize, len(data))]
		sum := md5.Sum(chunk)
		digest := hex.EncodeToString(sum[:])

		var stored struct {
			MD5 string `json:"md5"`
		}
		// A piece is addressed by its number, so sending it twice is harmless.
		err := c.call(ctx, teraboxCall{
			op: "terabox upload", method: http.MethodPost, route: "/rest/2.0/pcs/superfile2", base: base,
			query: url.Values{
				"method":   {"upload"},
				"path":     {target},
				"uploadid": {opened.UploadID},
				"partseq":  {strconv.Itoa(seq)},
			},
			file: chunk,
		}, &stored)
		if err != nil {
			return "", fmt.Errorf("piece %d of %d: %w", seq+1, count, err)
		}
		if !strings.EqualFold(stored.MD5, digest) {
			return "", fmt.Errorf("terabox upload: piece %d of %d did not arrive intact (sent %s, TeraBox holds %q)", seq+1, count, digest, stored.MD5)
		}
		blocks = append(blocks, digest)
	}

	blockList, err := json.Marshal(blocks)
	if err != nil {
		return "", err
	}
	var made teraboxCreated
	err = c.call(ctx, teraboxCall{
		op: "terabox upload", method: http.MethodPost, route: "/api/create",
		query: url.Values{"isdir": {"0"}, "rtype": {"1"}},
		form: url.Values{
			"path":        {target},
			"size":        {strconv.Itoa(len(data))},
			"uploadid":    {opened.UploadID},
			"target_path": {dir},
			"block_list":  {string(blockList)},
			"local_mtime": {now},
		},
	}, &made)
	if err != nil {
		return "", err
	}
	if made.Path == "" || path.Dir(made.Path) != path.Clean(dir) {
		return "", fmt.Errorf("terabox upload: TeraBox did not say it filed the part in %s (it said %q)", dir, made.Path)
	}
	if made.Size != int64(len(data)) {
		return "", fmt.Errorf("terabox upload: sent %d bytes and TeraBox made a file of %d", len(data), made.Size)
	}
	return path.Base(made.Path), nil
}

// locateUpload answers the scheme://host pieces of an upload are posted to,
// asking the region's data host the first time.
func (c *teraboxClient) locateUpload(ctx context.Context) (string, error) {
	c.mu.Lock()
	known, site, region, locate := c.uploadBase, c.site, c.region, c.locateBase
	c.mu.Unlock()
	if known != "" {
		return known, nil
	}

	if locate == "" {
		var err error
		if locate, err = teraboxRegionHost(site, region+"-data"); err != nil {
			return "", err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, locate+"/rest/2.0/pcs/file?method=locateupload", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", teraboxUserAgent)
	resp, _, err := doWithRetry(ctx, req)
	if err != nil {
		return "", fmt.Errorf("terabox upload: finding where uploads go: %w", err)
	}
	defer drainAndClose(resp)
	if !isSuccess(resp.StatusCode) {
		return "", httpError("terabox upload: finding where uploads go", resp)
	}
	var answer struct {
		Host string `json:"host"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer); err != nil {
		return "", fmt.Errorf("terabox upload: finding where uploads go: %w", err)
	}

	base := answer.Host
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	if u, err := url.Parse(base); err != nil || u.Host == "" || answer.Host == "" {
		return "", fmt.Errorf("terabox upload: TeraBox named no usable upload host (%q)", answer.Host)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.site == site { // not moved while asking
		c.uploadBase = base
	}
	return base, nil
}

// manage runs one of the file manager's operations on a list of entries and
// succeeds only if the service says every one of them was done.
func (c *teraboxClient) manage(ctx context.Context, op, opera string, entries any) error {
	list, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	var answer struct {
		Info []struct {
			Errno int64  `json:"errno"`
			Path  string `json:"path"`
		} `json:"info"`
	}
	err = c.call(ctx, teraboxCall{
		op: op, method: http.MethodPost, route: "/api/filemanager",
		query: url.Values{"onnest": {"fail"}, "opera": {opera}},
		form:  url.Values{"async": {"0"}, "filelist": {string(list)}, "ondup": {"newcopy"}},
	}, &answer)
	if err != nil {
		return err
	}
	for _, item := range answer.Info {
		if item.Errno != 0 {
			return &teraboxError{op: op, errno: item.Errno, body: item.Path}
		}
	}
	return nil
}

// remove deletes one path. TeraBox moves it to the account's recycle bin.
func (c *teraboxClient) remove(ctx context.Context, target string) error {
	return c.manage(ctx, "terabox delete", "delete", []string{target})
}

// rename gives the entry at target a new name in the same folder.
func (c *teraboxClient) rename(ctx context.Context, target, newName string) error {
	return c.manage(ctx, "terabox rename", "rename", []map[string]string{{"path": target, "newname": newName}})
}

// download fetches a file's bytes.
//
// There are two ways to an address the bytes come from, and the service has a
// history of one working while the other does not. The signed way — the one
// its own page uses — is tried first; the address a metadata lookup carries
// is the fallback, when the caller's lookup produced one.
func (c *teraboxClient) download(ctx context.Context, f teraboxFile) ([]byte, error) {
	link, err := c.signedLink(ctx, f.FsID.String())
	if err == nil {
		var data []byte
		if data, err = c.fetch(ctx, link); err == nil {
			return data, nil
		}
	}
	if f.Dlink == "" {
		return nil, err
	}
	data, fallbackErr := c.fetch(ctx, f.Dlink)
	if fallbackErr != nil {
		return nil, fmt.Errorf("%w; and by the lookup's own address: %v", err, fallbackErr)
	}
	return data, nil
}

// signedLink asks for a download address the way the web page does: with a
// signature made from two strings the home endpoint hands out.
func (c *teraboxClient) signedLink(ctx context.Context, fsID string) (string, error) {
	var home struct {
		Data struct {
			Sign1     string `json:"sign1"`
			Sign3     string `json:"sign3"`
			Timestamp int64  `json:"timestamp"`
		} `json:"data"`
	}
	err := c.call(ctx, teraboxCall{op: "terabox download", method: http.MethodGet, route: "/api/home/info"}, &home)
	if err != nil {
		return "", err
	}
	if home.Data.Sign1 == "" || home.Data.Sign3 == "" {
		return "", errors.New("terabox download: TeraBox handed out nothing to sign the request with")
	}
	sign, err := teraboxSign(home.Data.Sign3, home.Data.Sign1)
	if err != nil {
		return "", err
	}
	stamp := home.Data.Timestamp
	if stamp == 0 {
		stamp = time.Now().Unix()
	}

	var answer struct {
		Dlink []struct {
			Dlink string `json:"dlink"`
		} `json:"dlink"`
	}
	err = c.call(ctx, teraboxCall{
		op: "terabox download", method: http.MethodGet, route: "/api/download",
		query: url.Values{
			"type":      {"dlink"},
			"fidlist":   {"[" + fsID + "]"},
			"sign":      {sign},
			"vip":       {"2"},
			"timestamp": {strconv.FormatInt(stamp, 10)},
		},
	}, &answer)
	if err != nil {
		return "", err
	}
	if len(answer.Dlink) != 1 || answer.Dlink[0].Dlink == "" {
		return "", errors.New("terabox download: TeraBox gave no address for the file")
	}
	return answer.Dlink[0].Dlink, nil
}

// fetch downloads from an address the service handed out. The cookie goes
// along only to a host of the deployment the session is on: the address is
// data from an answer, and the cookie is the whole account.
func (c *teraboxClient) fetch(ctx context.Context, link string) ([]byte, error) {
	u, err := url.Parse(link)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("terabox download: %q is not an address", link)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", teraboxUserAgent)
	site, _ := c.session()
	if own, err := url.Parse(site); err == nil && u.Scheme == own.Scheme && teraboxDomain(u.Host) == teraboxDomain(own.Host) {
		req.Header.Set("Cookie", c.cookie)
	}

	resp, _, err := doWithRetry(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("terabox download: %w", err)
	}
	defer drainAndClose(resp)
	if !isSuccess(resp.StatusCode) {
		return nil, httpError("terabox download", resp)
	}
	return readAllBody(resp)
}
