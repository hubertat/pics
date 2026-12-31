package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hubertat/pics"
)

// ErrLost means that an upload has no usable answer, so the import must stop.
var ErrLost = errors.New("connection lost, run the import again")

const maxPreview = 16 << 20

var maxJSON int64 = 64 << 20 // of a browse answer or a save

// A shared connection is pinged when it was silent for pingWait, and is dead after three
// times as long without an answer: an ssh login may wait for the user, such as for Touch ID.
var pingWait = 5 * time.Second

// Client talks to the pics server. It is a Source and an Importer.
type Client struct {
	base string
	hc   *http.Client

	mu     sync.Mutex
	conns  []*sshConn
	closed bool
}

// NewClient returns a client of the server at base, such as "http://127.0.0.1:8787".
func NewClient(base string, hc *http.Client) *Client {
	return &Client{base: base, hc: hc}
}

// Dial returns a client that reaches server, "[user@]host[:port]", through ssh.
// The connection is opened by the first request.
func Dial(server string) (*Client, error) {
	user, hostport := "", server
	if i := strings.LastIndex(server, "@"); i >= 0 {
		user, hostport = server[:i+1], server[i+1:]
	}
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host, port, err = net.SplitHostPort(hostport + ":8787")
	}
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || n == 0 || host == "" || strings.HasPrefix(host, "-") || strings.HasPrefix(user, "-") {
		return nil, fmt.Errorf("%w server %q: want [user@]host[:port]", pics.ErrInvalid, server)
	}
	addr := net.JoinHostPort("127.0.0.1", port)
	c := &Client{base: "http://" + addr}
	c.hc = &http.Client{Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return c.ssh(addr, user+host)
		},
		MaxConnsPerHost:       1,
		ExpectContinueTimeout: time.Minute,
	}}
	return c, nil
}

// DialShared is Dial for browsing: requests share one HTTP/2 connection, which pings
// find dead.
func DialShared(server string) (*Client, error) {
	c, err := Dial(server)
	if err != nil {
		return nil, err
	}
	t := c.hc.Transport.(*http.Transport)
	t.Protocols = new(http.Protocols)
	t.Protocols.SetUnencryptedHTTP2(true)
	t.HTTP2 = &http.HTTP2Config{SendPingTimeout: pingWait, PingTimeout: 3 * pingWait}
	return c, nil
}

// ssh starts an ssh child that forwards its stdin and stdout to addr on host.
func (c *Client) ssh(addr, host string) (net.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, net.ErrClosed
	}
	// Not CommandContext: the connection outlives the request that dialled it.
	cmd := exec.Command("ssh", "-oServerAliveInterval=15", "-W", addr, "--", host)
	conn := &sshConn{cmd: cmd}
	cmd.Stderr = &conn.stderr
	cmd.WaitDelay = time.Second // an ssh master process can hold stderr open
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("ssh: %w", err)
	}
	// Not StdoutPipe: Wait would close it under a reader when a failed Write reaps the child.
	out, outChild, err := os.Pipe()
	if err != nil {
		in.Close()
		return nil, fmt.Errorf("ssh: %w", err)
	}
	cmd.Stdout = outChild
	err = cmd.Start()
	outChild.Close()
	if err != nil {
		in.Close()
		out.Close()
		return nil, fmt.Errorf("ssh: %w", err)
	}
	conn.in, conn.out = in, out
	c.conns = append(c.conns, conn)
	return conn, nil
}

// Close ends the ssh child and waits for it.
func (c *Client) Close() error {
	c.hc.CloseIdleConnections()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for _, conn := range c.conns {
		conn.Close()
	}
	return nil
}

// sshConn is the stdin and stdout of an ssh child as a net.Conn.
type sshConn struct {
	in     io.WriteCloser
	out    io.ReadCloser
	cmd    *exec.Cmd
	stderr tail
	reap   sync.Once
	failed error // why ssh ended by itself; set by wait
}

// wait reaps the child, and kills it if it does not end within d.
func (s *sshConn) wait(d time.Duration) {
	s.reap.Do(func() {
		defer time.AfterFunc(d, func() { s.cmd.Process.Kill() }).Stop()
		s.cmd.Wait()
		// An exit code means that ssh failed by itself; -1 is a kill.
		if st := s.cmd.ProcessState; st.ExitCode() > 0 {
			text := strings.TrimSpace(strings.ReplaceAll(string(s.stderr), "\r", ""))
			s.failed = sshError(strings.TrimSuffix(fmt.Sprintf("ssh failed (%v): %s", st, text), ": "))
		}
	})
}

// ended replaces err, the end of a pipe, with the reason that ssh had.
func (s *sshConn) ended(err error) error {
	s.wait(time.Second)
	return cmp.Or(s.failed, err)
}

func (s *sshConn) Read(p []byte) (int, error) {
	n, err := s.out.Read(p)
	if err != nil {
		err = s.ended(err)
	}
	return n, err
}

func (s *sshConn) Write(p []byte) (int, error) {
	n, err := s.in.Write(p)
	if err != nil {
		err = s.ended(err)
	}
	return n, err
}

func (s *sshConn) Close() error {
	s.in.Close()
	s.cmd.Process.Kill()
	s.wait(time.Second)
	s.out.Close()
	return nil
}

type sshError string

func (e sshError) Error() string { return string(e) }

// tail keeps the last 4 KiB written to it.
type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	*t = append(*t, p...)
	*t = (*t)[max(0, len(*t)-4096):]
	return len(p), nil
}

func (s *sshConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (s *sshConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (s *sshConn) SetDeadline(time.Time) error      { return nil }
func (s *sshConn) SetReadDeadline(time.Time) error  { return nil }
func (s *sshConn) SetWriteDeadline(time.Time) error { return nil }

// offline marks an error of the connection, unless the caller ended it.
func offline(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	return fmt.Errorf("%w: %w", ErrOffline, err)
}

// do sends req. Its errors are those of the connection, not of the server.
func (c *Client) do(req *http.Request) (*http.Response, error) {
	resp, err := c.hc.Do(req)
	if err == nil {
		return resp, nil
	}
	var withURL *url.Error
	if errors.As(err, &withURL) {
		err = withURL.Err // the URL is a screenful of query
	}
	var ssh sshError
	switch {
	case errors.As(err, &ssh):
		err = ssh
	case strings.Contains(err.Error(), "looked like an HTTP/1.1 header"):
		err = errors.New("the pics server is too old for this app")
	}
	return nil, offline(req.Context(), err)
}

func (c *Client) request(ctx context.Context, method, path string, q url.Values, body io.Reader) (*http.Request, error) {
	u := url.URL{Path: path, RawQuery: q.Encode()}
	return http.NewRequestWithContext(ctx, method, c.base+u.String(), body)
}

// statusError is nil for 200 and 201, else the server's error text wrapped in the pics error of the status.
func statusError(resp *http.Response) error {
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096)) // the status alone is enough if this fails
	var body struct{ Error string }
	text := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &body) == nil && body.Error != "" {
		text = body.Error
	}
	var kind error
	switch resp.StatusCode {
	case http.StatusBadRequest:
		kind = pics.ErrInvalid
	case http.StatusNotFound:
		kind = pics.ErrNotFound
		if body.Error == "" { // no such route
			return fmt.Errorf("the server version does not match this pics: %w: %s", kind, text)
		}
	case http.StatusConflict:
		kind = pics.ErrConflict
	case http.StatusUnprocessableEntity:
		kind = pics.ErrMismatch
	case http.StatusServiceUnavailable:
		kind = pics.ErrLocked
	default:
		return fmt.Errorf("server: %s: %s", resp.Status, text)
	}
	// The server's text starts with the kind already.
	return fmt.Errorf("server: %w: %s", kind, strings.TrimPrefix(text, kind.Error()+": "))
}

// send does one request and returns the response if the server accepted it.
func (c *Client) send(ctx context.Context, method, path string, q url.Values, body io.Reader) (*http.Response, error) {
	req, err := c.request(ctx, method, path, q, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	if err := statusError(resp); err != nil {
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// getJSON reads the answer to a GET.
func getJSON[T any](ctx context.Context, c *Client, path string, q url.Values) (v T, err error) {
	resp, err := c.send(ctx, http.MethodGet, path, q, nil)
	if err == nil {
		err = decode(ctx, resp, maxJSON+1, &v)
	}
	return v, err
}

// sendJSON sends in and reads the answer into out; the status is that of an accepted request.
func (c *Client) sendJSON(ctx context.Context, method, path string, in, out any) (status int, err error) {
	b, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	resp, err := c.send(ctx, method, path, nil, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, decode(ctx, resp, maxJSON+1, out)
}

// decode reads a JSON answer of less than n bytes and closes it.
func decode(ctx context.Context, resp *http.Response, n int64, v any) error {
	defer resp.Body.Close()
	r := &io.LimitedReader{R: resp.Body, N: n}
	err := json.NewDecoder(r).Decode(v)
	switch {
	case r.N <= 0:
		return fmt.Errorf("server: answer of more than %d MiB", maxJSON>>20)
	case err != nil:
		return offline(ctx, err)
	}
	return nil
}

// indexWarning is the error of an answer's warning: the change is saved but not indexed.
func indexWarning(text string) error {
	if text == "" {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrIndex, strings.TrimPrefix(text, ErrIndex.Error()+": "))
}

// Inventory returns what the server's archive holds.
func (c *Client) Inventory(ctx context.Context) (Inventory, error) {
	var inv Inventory
	resp, err := c.send(ctx, http.MethodGet, "/api/v1/inventory", nil, nil)
	if err == nil {
		err = decode(ctx, resp, math.MaxInt64, &inv) // it grows with the archive
	}
	if err != nil {
		return Inventory{}, fmt.Errorf("inventory: %w", err)
	}
	return inv, nil
}

// EnsureDay creates the day on the server unless it exists.
func (c *Client) EnsureDay(ctx context.Context, d pics.DaySpec) (created bool, err error) {
	var answer struct{ Warning string }
	status, err := c.sendJSON(ctx, http.MethodPost, "/api/v1/days", d, &answer)
	if err != nil {
		return false, fmt.Errorf("create day: %w", err)
	}
	return status == http.StatusCreated, indexWarning(answer.Warning)
}

// sentBody is an upload body that records why reading it failed and when the transport is done with it.
type sentBody struct {
	r    io.Reader
	left int64
	err  error
	done func()
}

func (b *sentBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.left -= int64(n)
	switch {
	case err == io.EOF && b.left > 0:
		b.err = fmt.Errorf("%d bytes short: %w", b.left, io.ErrUnexpectedEOF)
	case err != nil && err != io.EOF:
		b.err = err
	}
	return n, err
}

func (b *sentBody) Close() error {
	b.done()
	return nil
}

// Put sends one file. body is not read after Put returns.
func (c *Client) Put(ctx context.Context, u Upload, body io.Reader) (res PutResult, err error) {
	q := url.Values{
		"sha256": {string(u.Digest)},
		"import": {u.Origin.Import.UTC().Format(time.RFC3339Nano)},
		"source": {u.Origin.Source},
		"seen":   u.Seen,
	}
	if u.Origin.Device != "" {
		q.Set("device", u.Origin.Device)
	}
	req, err := c.request(ctx, http.MethodPut, "/api/v1/files/"+u.Path, q, nil)
	if err != nil {
		return PutResult{}, err
	}
	// The transport may still read the body after it has returned the response.
	sent := make(chan struct{})
	src := &sentBody{r: body, left: u.Size, done: sync.OnceFunc(func() { close(sent) })}
	if u.Size == 0 {
		req.Body = http.NoBody // any other reader would be sent chunked
		src.done()
	} else {
		req.Body = src
		req.ContentLength = u.Size
		req.Header.Set("Expect", "100-continue")
	}
	defer func() {
		<-sent
		if err != nil && src.err != nil {
			err = fmt.Errorf("upload %s: read source: %w", u.Path, src.err)
		}
	}()

	lost := func(err error) (PutResult, error) {
		return PutResult{}, fmt.Errorf("upload %s: %w: %w", u.Path, ErrLost, err)
	}
	resp, err := c.do(req)
	if err != nil {
		return lost(err)
	}
	defer resp.Body.Close() // runs before the wait: closing can end a blocked send
	if err := statusError(resp); err != nil {
		return PutResult{}, fmt.Errorf("upload %s: %w", u.Path, err)
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return lost(err)
	}
	switch res.Result {
	case "stored", "present", "recorded":
		return res, nil
	}
	return lost(fmt.Errorf("unknown result %q", res.Result))
}

// Verify passes each check of the server's archive below path to report; "" is the whole library.
func (c *Client) Verify(ctx context.Context, path string, report func(pics.Check) error) error {
	q := url.Values{}
	if path != "" {
		q.Set("path", path)
	}
	resp, err := c.send(ctx, http.MethodPost, "/api/v1/verify", q, nil)
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var line struct {
			pics.Check
			Done bool
		}
		if err := dec.Decode(&line); err != nil {
			return fmt.Errorf("verification incomplete: %w", offline(ctx, err))
		}
		if line.Done {
			return nil
		}
		if err := report(line.Check); err != nil {
			return err
		}
	}
}
