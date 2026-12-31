// Command pics keeps a photo archive on disk: it imports memory cards, verifies, indexes and browses.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/charmbracelet/x/term"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
	"github.com/hubertat/pics/archive"
	"github.com/hubertat/pics/index"
	"github.com/hubertat/pics/tui"
	"github.com/hubertat/pics/web"
)

const (
	exitOK          = 0
	exitFailed      = 1 // could not finish: connection, lock, I/O
	exitUsage       = 2
	exitFindings    = 3
	exitInterrupted = 130
)

const usage = `usage: pics COMMAND [arguments]

  import   copy a memory card into a collection on the server
  verify   check archived files against their recorded checksums
  reindex  rebuild the index of a library
  web      serve a library to browsers and to import
  tui      browse, rate and tag a library in the terminal

"pics COMMAND -h" shows the arguments of a command.
`

var usages = map[string]string{
	"import": `usage: pics import SOURCE --server HOST[:PORT] --collection PATH [--title TEXT]
       [--only DAY[/CAPTURE]]... [--copy-existing] [--plan] [--yes]

  --server HOST[:PORT]  the pics server, reached through ssh (port 8787)
  --collection PATH     collection in the library, such as 2026-10-kampinos
  --title TEXT          title of a new collection
  --only DAY[/CAPTURE]  copy only this day or capture; may be repeated
  --copy-existing       copy also what is already elsewhere in the archive
  --plan                compare and report, copy nothing
  --yes                 copy without questions
Exit status 3 means that not every file of the card is in the archive.
`,
	"verify": `usage: pics verify DIR [--json]
       pics verify --server HOST[:PORT] [PATH] [--json]

  DIR                   any directory; it needs no library above it
  --server HOST[:PORT]  verify on the server: the library, or PATH inside it
  --json                print every result as one JSON line
`,
	"reindex": "usage: pics reindex DIR [--index FILE]\n\n  --index FILE  index file (DIR/.pics-index.sqlite)\n",
	"web":     "usage: pics web DIR [--listen ADDRESS:PORT] [--index FILE]\n\n  --listen ADDRESS:PORT  address to serve on (127.0.0.1:8787)\n  --index FILE           index file (DIR/.pics-index.sqlite)\n",
	"tui":     "usage: pics tui DIR [--index FILE]\n\n  --index FILE  index file (DIR/.pics-index.sqlite)\n",
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop) // a second signal kills
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, isTerminal))
}

func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

// cli is the surroundings of one command.
type cli struct {
	in         io.Reader
	out, err   io.Writer
	isTerminal func(stream any) bool
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, isTerminal func(any) bool) int {
	c := &cli{stdin, stdout, stderr, isTerminal}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	commands := map[string]func(context.Context, []string) int{
		"import": c.importCard, "verify": c.verify, "reindex": c.reindex, "web": c.web, "tui": c.tui,
	}
	switch name := args[0]; {
	case name == "help" || name == "-h" || name == "-help" || name == "--help":
		text := usage
		if len(args) > 1 && usages[args[1]] != "" {
			text = usages[args[1]]
		}
		fmt.Fprint(stdout, text)
		return exitOK
	case commands[name] == nil:
		fmt.Fprintf(stderr, "pics: unknown command %q\n\n%s", name, usage)
		return exitUsage
	default:
		return commands[name](ctx, args[1:])
	}
}

// parse returns the positional arguments; flags may stand before, between and after
// them. With ok false the command ends with code.
func (c *cli) parse(fs *flag.FlagSet, args []string) (pos []string, code int, ok bool) {
	fs.SetOutput(io.Discard)
	var rest []string // after "--" nothing is a flag
	if i := slices.Index(args, "--"); i >= 0 {
		args, rest = args[:i], args[i+1:]
	}
	for {
		if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(c.out, usages[fs.Name()])
			return nil, exitOK, false
		} else if err != nil {
			return nil, c.usageError(fs.Name(), err.Error()), false
		}
		if fs.NArg() == 0 {
			return append(pos, rest...), exitOK, true
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
}

func (c *cli) usageError(command, text string) int {
	fmt.Fprintf(c.err, "pics %s: %s\n\n%s", command, text, usages[command])
	return exitUsage
}

// fail reports the error that ends a command.
func (c *cli) fail(ctx context.Context, err error) int {
	if ctx.Err() != nil {
		fmt.Fprintln(c.err, "pics: interrupted")
		return exitInterrupted
	}
	fmt.Fprintln(c.err, "pics:", err)
	return exitFailed
}

// openLibrary parses "DIR [--index FILE]" and the flags already in fs, and opens both.
// A nil App means that the command ends with code.
func (c *cli) openLibrary(ctx context.Context, fs *flag.FlagSet, args []string) (a *app.App, done func(), code int) {
	indexPath := fs.String("index", "", "")
	pos, code, ok := c.parse(fs, args)
	if !ok {
		return nil, nil, code
	}
	if len(pos) != 1 {
		return nil, nil, c.usageError(fs.Name(), "give one library directory")
	}
	lib, err := archive.Open(pos[0])
	if err != nil {
		return nil, nil, c.fail(ctx, err)
	}
	*indexPath = cmp.Or(*indexPath, filepath.Join(pos[0], ".pics-index.sqlite"))
	// Before SQLite opens, and so creates, the file.
	var ix *index.Index
	if err = lib.CheckIndex(*indexPath); err == nil {
		ix, err = index.Open(*indexPath)
	}
	if err != nil {
		lib.Close()
		code = c.fail(ctx, err)
		if errors.Is(err, pics.ErrInvalid) {
			code = exitUsage
		}
		return nil, nil, code
	}
	return app.New(lib, ix), func() { ix.Close(); lib.Close() }, exitOK
}

func (c *cli) reindex(ctx context.Context, args []string) int {
	a, done, code := c.openLibrary(ctx, flag.NewFlagSet("reindex", flag.ContinueOnError), args)
	if a == nil {
		return code
	}
	defer done()
	problems, err := a.Reindex(ctx)
	if err != nil {
		return c.fail(ctx, err)
	}
	for _, p := range problems {
		fmt.Fprintln(c.out, clean(p.Path+": "+p.Text))
	}
	fmt.Fprintf(c.out, "index rebuilt, %s\n", pics.Count(len(problems), "problem"))
	if len(problems) > 0 {
		return exitFindings
	}
	return exitOK
}

func (c *cli) web(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8787", "")
	a, done, code := c.openLibrary(ctx, fs, args)
	if a == nil {
		return code
	}
	defer done()
	handler, err := web.Handler(a, *listen)
	if err != nil {
		return c.usageError("web", "--listen: "+err.Error())
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return c.fail(ctx, err)
	}
	defer ln.Close()
	if err := a.EnsureIndex(ctx); err != nil {
		return c.fail(ctx, err)
	}
	fmt.Fprintf(c.out, "listening on http://%s\n", ln.Addr())
	if !ln.Addr().(*net.TCPAddr).IP.IsLoopback() {
		fmt.Fprintln(c.err, "WARNING: not a loopback address. There are no logins: whoever can reach this port\ncan see, change and add to the library.")
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, Protocols: new(http.Protocols)}
	// The desktop client shares one connection; browsers and import keep HTTP/1.1.
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		return c.fail(ctx, err)
	case <-ctx.Done():
	}
	grace, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if srv.Shutdown(grace) != nil {
		srv.Close()
	}
	return exitOK // being stopped is how a server ends
}

func (c *cli) tui(ctx context.Context, args []string) int {
	a, done, code := c.openLibrary(ctx, flag.NewFlagSet("tui", flag.ContinueOnError), args)
	if a == nil {
		return code
	}
	defer done()
	err := a.EnsureIndex(ctx)
	if err == nil {
		err = tui.Run(ctx, a)
	}
	if err != nil {
		return c.fail(ctx, err)
	}
	return exitOK
}

func (c *cli) verify(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")
	pos, code, ok := c.parse(fs, args)
	if !ok {
		return code
	}
	var check func(report func(pics.Check) error) error
	switch {
	case *server != "" && len(pos) <= 1:
		client, err := app.Dial(*server)
		if err != nil {
			return c.usageError("verify", err.Error())
		}
		defer client.Close()
		check = func(report func(pics.Check) error) error {
			return client.Verify(ctx, strings.Join(pos, ""), report)
		}
	case *server == "" && len(pos) == 1:
		check = func(report func(pics.Check) error) error { return archive.Verify(ctx, pos[0], report) }
	default:
		return c.usageError("verify", "give one directory, or --server and at most one path")
	}

	total, count := 0, map[string]int{}
	// JSON lines on the same terminal would run into the progress line.
	progress := &line{w: c.err, on: c.isTerminal(c.err) && !(*asJSON && c.isTerminal(c.out))}
	enc := json.NewEncoder(c.out)
	err := check(func(r pics.Check) (err error) {
		total++
		count[r.Status]++
		if *asJSON {
			err = enc.Encode(r)
		} else if r.Status != "ok" {
			progress.clear()
			text := fmt.Sprintf("%-10s  %s", r.Status, r.Path)
			if r.Text != "" {
				text += ": " + r.Text
			}
			fmt.Fprintln(c.out, clean(text))
		}
		progress.show("%d checked  %s", total, r.Path)
		return err
	})
	progress.clear()
	if *asJSON {
		if err == nil {
			err = enc.Encode(map[string]bool{"done": true})
		}
	} else if total > 0 {
		text := fmt.Sprintf("%d checked, %s", total, tally(count, "ok", "changed", "missing", "unrecorded", "malformed", "unreadable"))
		if err != nil {
			text += "; INCOMPLETE, not everything was checked"
		}
		fmt.Fprintln(c.out, text)
	}
	switch {
	case errors.Is(err, pics.ErrInvalid): // the server refused PATH
		c.fail(ctx, err)
		return exitUsage
	case err != nil:
		return c.fail(ctx, err)
	case total == 0:
		return c.fail(ctx, errors.New("no files found; is the archive mounted?"))
	case count["ok"] < total:
		return exitFindings
	}
	return exitOK
}

// line is the one progress line of a terminal; off a terminal it shows nothing.
type line struct {
	w    io.Writer
	on   bool
	last time.Time // zero: nothing to clear
}

func (l *line) show(format string, args ...any) {
	if !l.on || time.Since(l.last) < 100*time.Millisecond {
		return
	}
	l.last = time.Now()
	text := []rune(clean(fmt.Sprintf(format, args...)))
	fmt.Fprintf(l.w, "\r\x1b[K%s", string(text[:min(len(text), 79)]))
}

func (l *line) clear() {
	if !l.last.IsZero() {
		fmt.Fprint(l.w, "\r\x1b[K")
		l.last = time.Time{}
	}
}

// clean quotes text that would garble the terminal, such as the macOS file "Icon\r".
func clean(s string) string {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return strconv.Quote(s)
	}
	return s
}
