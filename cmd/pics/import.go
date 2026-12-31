package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

func (c *cli) importCard(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	server := fs.String("server", "", "")
	collection := fs.String("collection", "", "")
	title := fs.String("title", "", "")
	var only []string
	fs.Func("only", "", func(s string) error { only = append(only, s); return nil })
	copyExisting := fs.Bool("copy-existing", false, "")
	planOnly := fs.Bool("plan", false, "")
	yes := fs.Bool("yes", false, "")
	pos, code, ok := c.parse(fs, args)
	switch {
	case !ok:
		return code
	case len(pos) != 1 || *server == "" || *collection == "":
		return c.usageError("import", "give one SOURCE, --server and --collection")
	case !*yes && !*planOnly && !c.isTerminal(c.in):
		return c.usageError("import", "no terminal to ask on: add --yes to copy, or --plan to only compare")
	}
	if err := pics.CheckPath(*collection); err != nil {
		return c.usageError("import", "--collection: "+err.Error())
	}
	client, err := app.Dial(*server)
	if err != nil {
		return c.usageError("import", err.Error())
	}
	defer client.Close()
	card, err := app.ScanCard(ctx, pos[0])
	if err != nil {
		return c.fail(ctx, err)
	}
	inv, err := client.Inventory(ctx)
	if err != nil {
		return c.fail(ctx, err)
	}
	progress := &line{w: c.err, on: c.isTerminal(c.err)}
	plan, err := app.Compare(ctx, card, inv, *collection, progress.bytes("comparing"))
	progress.clear()
	if err != nil {
		return c.fail(ctx, err)
	}
	plan.Title = *title
	if err := plan.Select(only, *copyExisting); err != nil {
		return c.usageError("import", "--only: "+err.Error())
	}
	fmt.Fprintf(c.out, "%s -> %s, collection %s\n", clean(pos[0]), *server, *collection)
	c.showPlan(plan)
	c.showAccount(plan.Preview(), plan.Bytes(), true)
	files := plan.Pending("")
	switch {
	case *planOnly:
		return accountCode(plan.Summary())
	case len(files) == 0:
		return accountCode(plan.Summary())
	case !*yes:
		err := c.confirm(ctx, plan, *server, only, *copyExisting)
		switch {
		case ctx.Err() != nil: // Transfer then sends nothing, and the summary follows
			fmt.Fprintln(c.out)
		case err != nil:
			fmt.Fprintln(c.out, "Nothing copied.")
			return accountCode(plan.Summary())
		}
		files = plan.Pending("")
	}
	warned := len(plan.Problems)
	err = app.Transfer(ctx, card, client, plan, progress.bytes("copying"))
	progress.clear()
	if errors.Is(err, app.ErrLost) {
		time.Sleep(200 * time.Millisecond) // Ctrl-C ends ssh too, maybe before its signal reaches ctx
	}
	failed := false
	for _, f := range files {
		switch f.Outcome {
		case app.OutcomeFailed:
			failed = true
			if ctx.Err() != nil && strings.HasSuffix(f.Err, context.Canceled.Error()) {
				f.Err = "interrupted"
			}
		case "":
			f.Err = "not sent"
		}
	}
	for _, p := range plan.Problems[warned:] {
		fmt.Fprintln(c.out, clean("WARNING: "+p.Path+": "+p.Text))
	}
	s := plan.Summary()
	c.showAccount(s, 0, false)
	c.showPartial(plan)
	switch {
	case ctx.Err() != nil:
		fmt.Fprintln(c.out, "Interrupted. Run the import again to copy the rest.")
		return exitInterrupted
	case err != nil:
		return c.fail(ctx, fmt.Errorf("import stopped: %w", err))
	case failed:
		return exitFailed
	}
	return accountCode(s)
}

func accountCode(s app.Summary) int {
	if len(s.NotInArchive) > 0 || len(s.Unread) > 0 {
		return exitFindings
	}
	return exitOK
}

// tally lists the counts of names that are not zero.
func tally(counts map[string]int, names ...string) string {
	var parts []string
	for _, name := range names {
		if counts[name] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[name], name))
		}
	}
	return strings.Join(parts, ", ")
}

// showPlan prints the days and what a person should look at before copying.
func (c *cli) showPlan(p *app.Plan) {
	width := 3
	for _, d := range p.Days {
		width = max(width, len([]rune(clean(d.Name))))
	}
	fmt.Fprintf(c.out, "\n  #  %-*s  %-10s  CAPTURES  FILES      SIZE\n", width, "DAY", "DATE")
	var joins, at, problems []string
	elsewhere := map[string]int{}
	for i, d := range p.Days {
		pending := p.Pending(d.Name)
		files := slices.Clone(d.Others)
		for _, capture := range d.Captures {
			files = append(files, capture.Files...)
			var added []string
			for j := range capture.Files {
				f := &capture.Files[j]
				if capture.Joins && slices.Contains(pending, f) && (f.State == app.StateAbsent || f.State == app.StateMissing) {
					added = append(added, f.Name)
				}
			}
			if len(added) > 0 {
				joins = append(joins, d.Name+"/"+capture.Key+": adds "+strings.Join(added, ", "))
			}
		}
		var bytes int64
		counts := map[string]int{}
		for _, f := range files {
			bytes += f.Size
			counts[[...]string{pics.Other: "other", pics.JPEG: "JPEG", pics.RAW: "RAW"}[pics.KindOf(f.Name)]]++
			counts[f.Status()]++
			if f.State != app.StatePresent && len(f.Elsewhere) > 0 {
				elsewhere[d.Name+" at "+path.Dir(f.Elsewhere[0])]++
			}
		}
		note := ""
		if d.New {
			note = "  new day"
		}
		fmt.Fprintf(c.out, "%3d  %-*s  %-10s  %8d  %5d  %8s%s\n     %s: %s\n", i+1, width, clean(d.Name), cmp.Or(d.Date, "no date"),
			len(d.Captures), len(files), pics.Size(bytes), note, tally(counts, "JPEG", "RAW", "other"),
			tally(counts, "new", "already there", "only elsewhere", "missing there", "unknown", "conflict"))
	}

	c.section("JOINS a capture that is in the archive; check that it is the same shot:", joins)
	for _, key := range slices.Sorted(maps.Keys(elsewhere)) {
		at = append(at, pics.Count(elsewhere[key], "file")+" of "+key)
	}
	c.section("Same content elsewhere in the archive:", at)
	for _, pr := range p.Problems {
		problems = append(problems, pr.Path+": "+pr.Text)
	}
	c.section("PROBLEMS in the archive:", problems)
}

// section prints a headed list, or nothing for an empty one.
func (c *cli) section(head string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(c.out, "\n%s\n", head)
	for _, l := range lines {
		fmt.Fprintf(c.out, "  %s\n", clean(l))
	}
}

// showAccount adds up every card file; planned is the account before a transfer.
func (c *cli) showAccount(s app.Summary, bytes int64, planned bool) {
	copied, recorded := "copied and verified now", "already there, verified now and recorded"
	elsewhere, listed := "already in the archive, only elsewhere", "NOT in the archive:"
	if planned {
		copied, recorded = "to copy, "+pics.Size(bytes), "to verify and record"
		elsewhere, listed = "only elsewhere in the archive, not copied", "will NOT be copied:"
	}
	row := func(n int, text string) {
		if n > 0 {
			fmt.Fprintf(c.out, "%7d  %s\n", n, text)
		}
	}
	fmt.Fprintf(c.out, "\n%s on the card\n", pics.Count(s.Total, "file"))
	row(s.Copied, copied)
	row(s.Recorded, recorded)
	row(s.Matched, "already in the archive, matched by recorded checksum")
	row(s.Elsewhere, elsewhere)
	row(len(s.NotInArchive), listed)
	// Conflicts and failures come last, so that what was merely left out does not bury them.
	var left, refused []string
	for _, l := range s.NotInArchive {
		if strings.HasSuffix(l, ": not selected") {
			left = append(left, l)
		} else {
			refused = append(refused, l)
		}
	}
	if planned && len(left) > 0 {
		left = []string{pics.Count(len(left), "file") + " not selected"}
	}
	for _, l := range slices.Concat(left, refused) {
		fmt.Fprintf(c.out, "         %s\n", clean(l))
	}
	c.section("SCAN INCOMPLETE: these card directories could not be read, their files are not counted:", s.Unread)
	if planned && s.Copied+s.Recorded > 0 {
		return
	}
	if planned {
		fmt.Fprintln(c.out, "\nNothing to copy.")
	}
	// People erase the card on this line.
	if accountCode(s) == exitOK {
		fmt.Fprintln(c.out, "\nAll files on the card are in the archive.")
	} else {
		fmt.Fprintln(c.out, "\nNOT all files on the card are in the archive.")
	}
}

func (c *cli) showPartial(p *app.Plan) {
	var partial []string
	for _, d := range p.Days {
		for _, capture := range d.Captures {
			if capture.Partial {
				partial = append(partial, d.Name+"/"+capture.Key)
			}
		}
	}
	c.section("PARTLY in the archive, some files of these captures are not there:", partial)
}

// confirm asks which days to copy, unless only names them, and describes the new
// ones. Nil means that the user wants the copy.
func (c *cli) confirm(ctx context.Context, p *app.Plan, server string, only []string, copyExisting bool) error {
	in := bufio.NewReader(c.in)
	ask := func(question string) (string, error) {
		fmt.Fprint(c.out, question)
		var answer string
		var err error
		read := make(chan struct{})
		go func() {
			answer, err = in.ReadString('\n')
			close(read)
		}()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-read:
			return strings.TrimSpace(answer), err
		}
	}

days:
	for len(only) == 0 {
		answer, err := ask("\nDays to copy (numbers or names), empty for all: ")
		if err != nil {
			return err
		}
		var chosen []string
		for _, word := range strings.FieldsFunc(answer, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
			i := slices.IndexFunc(p.Days, func(d app.PlanDay) bool { return d.Name == word })
			if n, err := strconv.Atoi(word); i < 0 && err == nil && n >= 1 && n <= len(p.Days) {
				i = n - 1
			}
			if i < 0 {
				fmt.Fprintf(c.out, "There is no day %q.\n", word)
				continue days
			}
			chosen = append(chosen, p.Days[i].Name)
		}
		if len(chosen) > 0 {
			if err := p.Select(chosen, copyExisting); err != nil {
				return err
			}
			c.showAccount(p.Preview(), p.Bytes(), true)
		}
		break
	}
	if len(p.Pending("")) == 0 {
		return errors.New("nothing to copy")
	}
	for i, d := range p.Days {
		if !d.New || len(p.Pending(d.Name)) == 0 {
			continue
		}
		answer, err := ask(fmt.Sprintf("Description of the new day %s (%s), empty for none: ", clean(d.Name), cmp.Or(d.Date, "no date")))
		if err != nil {
			return err
		}
		p.Days[i].Description = answer
	}
	s := p.Preview()
	question := fmt.Sprintf("\nCopy %s (%s)", pics.Count(s.Copied, "file"), pics.Size(p.Bytes()))
	if s.Recorded > 0 {
		question += fmt.Sprintf(", verify and record %d,", s.Recorded)
	}
	question += " to " + server + "? [y/N] "
	if len(p.Unread) > 0 {
		question = "\nThe card scan is INCOMPLETE." + question
	}
	answer, err := ask(question)
	if err != nil {
		return err
	}
	if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
		return errors.New("not confirmed")
	}
	return nil
}

func (l *line) bytes(verb string) app.Progress {
	return func(file string, done, total int64) {
		l.show("%s %s of %s  %s", verb, pics.Size(done), pics.Size(total), file)
	}
}
