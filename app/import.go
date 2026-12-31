package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/hubertat/pics"
)

// State is what the target holds for a card file, before transfer.
type State string

const (
	StateAbsent   State = "absent"
	StateMissing  State = "missing"
	StatePresent  State = "present"
	StateUnknown  State = "unknown"
	StateConflict State = "conflict"
)

// Outcome is what Transfer did with a file; "" means not sent.
type Outcome string

const (
	OutcomeStored   Outcome = "stored"
	OutcomePresent  Outcome = "present"
	OutcomeRecorded Outcome = "recorded"
	OutcomeConflict Outcome = "conflict"
	OutcomeFailed   Outcome = "failed"
	OutcomeHeld     Outcome = "held"
)

// PlanFile is one card file; Source is its path relative to the card root.
type PlanFile struct {
	Source, Name string
	Size         int64
	Digest       pics.Digest
	Exif         pics.Exif
	State        State
	Elsewhere    []string
	Outcome      Outcome
	Err          string
	Selected     bool
	modTime      time.Time // at the scan
}

// Status is State in words for a reader.
func (f PlanFile) Status() string {
	switch {
	case f.State == StateAbsent && len(f.Elsewhere) > 0:
		return "only elsewhere"
	case f.State == StateAbsent:
		return "new"
	case f.State == StatePresent:
		return "already there"
	case f.State == StateMissing:
		return "missing there"
	}
	return string(f.State)
}

// unusable marks a file that cannot be sent.
func (f *PlanFile) unusable(why string) { f.State, f.Err = StateUnknown, why }

// atTarget reports whether the file is at its destination now.
func (f PlanFile) atTarget() bool {
	switch f.Outcome {
	case OutcomeStored, OutcomePresent, OutcomeRecorded:
		return true
	}
	return f.Outcome == "" && f.State == StatePresent
}

// PlanCapture is the card's part of one capture.
type PlanCapture struct {
	Key                  string
	Files                []PlanFile
	Problem              string
	Partial, Held, Joins bool
	archived             []string // names of the capture's files at the target
}

// PlanDay is a source day directory; New means that the day is not in the archive yet.
type PlanDay struct {
	Source, Name, Date, Device, Description string
	New                                     bool
	Captures                                []PlanCapture
	Others                                  []PlanFile
}

// Plan is the comparison of a card with the target. Outside holds the files outside day
// directories, Unread the card directories that could not be listed.
type Plan struct {
	Collection, Title string
	Unread            []string
	Days              []PlanDay
	Outside           []PlanFile
	Problems          []pics.Problem
}

// Summary accounts for every card file. Matched are at the target by record, Elsewhere only elsewhere.
type Summary struct {
	Total, Copied, Recorded, Matched, Elsewhere int
	NotInArchive, Unread                        []string
}

// Progress is told how many bytes of the total are done.
type Progress func(path string, done, total int64)

// group is what is transferred or held back together: a capture, or a single file.
type group struct {
	day     *PlanDay     // nil outside day directories
	capture *PlanCapture // nil for a single file
	files   []*PlanFile
}

// groups lists every file of the plan, once.
func (p *Plan) groups() (all []group) {
	refs := func(files []PlanFile) (r []*PlanFile) {
		for i := range files {
			r = append(r, &files[i])
		}
		return r
	}
	for i := range p.Days {
		d := &p.Days[i]
		for j := range d.Captures {
			all = append(all, group{d, &d.Captures[j], refs(d.Captures[j].Files)})
		}
		for _, f := range refs(d.Others) {
			all = append(all, group{day: d, files: []*PlanFile{f}})
		}
	}
	for _, f := range refs(p.Outside) {
		all = append(all, group{files: []*PlanFile{f}})
	}
	return all
}

// Compare states what the target holds of every card file, for an import into collection.
func Compare(ctx context.Context, card *Card, inv Inventory, collection string, pr Progress) (*Plan, error) {
	if err := pics.CheckPath(collection); err != nil {
		return nil, err
	}
	if pr == nil {
		pr = func(string, int64, int64) {}
	}
	type content struct {
		digest pics.Digest
		size   int64
	}
	at := map[string]pics.Entry{}
	folded := map[string]bool{} // a name that differs only in case conflicts
	sizes := map[int64]bool{}
	copies := map[content][]string{}
	archived := map[string][]string{} // filenames by day
	for _, e := range inv.Files {
		at[e.Path] = e
		folded[strings.ToLower(e.Path)] = true
		if e.Missing {
			continue
		}
		sizes[e.Size] = true
		archived[path.Dir(e.Path)] = append(archived[path.Dir(e.Path)], path.Base(e.Path))
		if e.Digest != "" {
			k := content{e.Digest, e.Size}
			copies[k] = append(copies[k], e.Path)
		}
	}

	plan := &Plan{Collection: collection, Unread: slices.Clone(card.unread), Problems: slices.Clone(inv.Problems), Outside: slices.Clone(card.outside)}
	for _, d := range card.days {
		d.Others = slices.Clone(d.Others)
		plan.Days = append(plan.Days, d)
	}
	// dest is where a file would go, "" outside day directories. Until the days are
	// arranged into captures, every group is a single file.
	dest := func(g group) string {
		if g.day == nil {
			return ""
		}
		return collection + "/" + g.day.Name + "/" + g.files[0].Name
	}
	needsHash := func(g group) bool {
		f := g.files[0]
		return f.Err == "" && (at[dest(g)].Digest != "" || sizes[f.Size])
	}
	var done, total int64
	for _, g := range plan.groups() {
		if needsHash(g) {
			total += g.files[0].Size
		}
	}
	for _, g := range plan.groups() {
		f, to := g.files[0], dest(g)
		if needsHash(g) {
			digest, err := card.hash(ctx, *f, func(n int64) { pr(f.Source, done+n, total) })
			done += f.Size
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				f.unusable(err.Error())
			}
			f.Digest = digest
		}
		others := slices.Sorted(slices.Values(copies[content{f.Digest, f.Size}]))
		f.Elsewhere = slices.DeleteFunc(others, func(other string) bool { return other == to })
		e, exists := at[to]
		switch {
		case f.Err != "":
		case !exists && !folded[strings.ToLower(to)]:
			f.State = StateAbsent
		case exists && e.Digest == "" && e.Size == f.Size:
			f.State = StateUnknown
		case exists && e.Digest == f.Digest && e.Missing:
			f.State = StateMissing
		case exists && e.Digest == f.Digest && e.Size == f.Size:
			f.State = StatePresent
		default:
			f.State = StateConflict
		}
	}
	for i := range plan.Days {
		dayPath := collection + "/" + plan.Days[i].Name
		plan.Days[i].arrange(dayPath, inv, archived[dayPath])
	}
	plan.markPartial()
	return plan, nil
}

// arrange sorts the day's files into captures, together with what the archive holds there.
func (d *PlanDay) arrange(dayPath string, inv Inventory, archived []string) {
	i := slices.IndexFunc(inv.Days, func(s pics.DayState) bool { return s.Path == dayPath })
	var state pics.DayState
	if d.New = i < 0; !d.New {
		state = inv.Days[i]
	}
	broken := ""
	for _, pr := range inv.Problems {
		switch pr.Path {
		case dayPath, dayPath + "/.pics", dayPath + "/SHA256SUMS", dayPath + "/.pics-imports":
			broken = "malformed day: " + pr.Path + ": " + pr.Text
		}
	}

	files := d.Others
	d.Others = nil
	onCard := map[string]PlanFile{}
	var all []pics.File
	for _, f := range files {
		if broken != "" && f.Err == "" {
			f.unusable(broken)
		}
		if pics.CheckName(f.Name) != nil {
			d.Others = append(d.Others, f)
			continue
		}
		onCard[f.Name] = f
		all = append(all, pics.File{Name: f.Name})
	}
	there := map[string]bool{}
	for _, name := range archived {
		there[name] = true
		if _, ok := onCard[name]; !ok {
			all = append(all, pics.File{Name: name})
		}
	}

	grouped := pics.NewDay(dayPath, pics.Meta{Captures: state.Captures}, all)
	for _, g := range grouped.Captures {
		c := PlanCapture{Key: g.Key, Problem: g.Problem, Held: g.Problem != ""}
		for _, gf := range g.Files {
			if there[gf.Name] {
				c.archived = append(c.archived, gf.Name)
			}
			if f, ok := onCard[gf.Name]; ok {
				c.Files = append(c.Files, f)
			}
		}
		for _, f := range c.Files {
			c.Held = c.Held || f.State == StateConflict || f.Err != ""
			// Unknown and conflicting names are already there; the rest would be added.
			c.Joins = c.Joins || len(c.archived) > 0 && !f.atTarget() && f.State != StateUnknown && f.State != StateConflict
		}
		if len(c.Files) > 0 {
			d.Captures = append(d.Captures, c)
		}
	}
	for _, o := range grouped.Others {
		if f, ok := onCard[o.Name]; ok {
			d.Others = append(d.Others, f)
		}
	}
}

// markPartial marks the captures of which the target holds some files but not every card file.
func (p *Plan) markPartial() {
	for _, g := range p.groups() {
		if g.capture == nil {
			continue
		}
		there := slices.ContainsFunc(g.capture.archived, func(name string) bool {
			return !slices.ContainsFunc(g.files, func(f *PlanFile) bool { return f.Name == name })
		})
		lacking := false
		for _, f := range g.files {
			there = there || f.atTarget()
			lacking = lacking || !f.atTarget()
		}
		g.capture.Partial = there && lacking
	}
}

// Select marks the files to transfer. only holds DAY or DAY/CAPTURE names; nil means everything.
func (p *Plan) Select(only []string, copyExisting bool) error {
	found := map[string]bool{}
	for _, g := range p.groups() {
		if g.day == nil {
			continue
		}
		found[g.day.Name] = true
		wanted := only == nil || slices.Contains(only, g.day.Name)
		if g.capture != nil {
			name := g.day.Name + "/" + g.capture.Key
			found[name] = true
			wanted = wanted || slices.Contains(only, name)
		}
		// A capture is skipped only as a whole, so that a pair stays together.
		needed := copyExisting || slices.ContainsFunc(g.files, func(f *PlanFile) bool {
			return f.State != StatePresent && len(f.Elsewhere) == 0
		})
		for _, f := range g.files {
			f.Selected = wanted && needed && f.State != StatePresent
		}
	}
	for _, name := range only {
		if !found[name] {
			return fmt.Errorf("%w selection %q: no such day or capture on the card", pics.ErrInvalid, name)
		}
	}
	return nil
}

// sends reports whether Transfer sends f, of a group that is held back or not.
func (f PlanFile) sends(held bool) bool {
	return f.Selected && !held && f.Err == "" && f.State != StateConflict
}

// Pending lists the files that Transfer will send, of the day with this name or, for "",
// of all days.
func (p *Plan) Pending(day string) (files []*PlanFile) {
	for _, g := range p.groups() {
		if g.day == nil || day != "" && g.day.Name != day {
			continue
		}
		for _, f := range g.files {
			if f.sends(g.capture != nil && g.capture.Held) {
				files = append(files, f)
			}
		}
	}
	return files
}

// Bytes is the size of the pending files to copy. Unknown files are only verified and
// recorded by the target, which needs no bytes.
func (p *Plan) Bytes() (n int64) {
	for _, f := range p.Pending("") {
		if f.State != StateUnknown {
			n += f.Size
		}
	}
	return n
}

// Preview is the account as if every pending file succeeded. It leaves the plan unchanged.
func (p *Plan) Preview() Summary {
	assumed := map[*PlanFile]Outcome{}
	for _, f := range p.Pending("") {
		assumed[f] = OutcomeStored
		if f.State == StateUnknown {
			assumed[f] = OutcomeRecorded
		}
	}
	return p.account(assumed)
}

// Summary counts each card file once.
func (p *Plan) Summary() Summary { return p.account(nil) }

// account is Summary with the outcomes in assumed in place of those of the plan.
func (p *Plan) account(assumed map[*PlanFile]Outcome) Summary {
	s := Summary{Unread: p.Unread}
	for _, g := range p.groups() {
		held := ""
		if g.day == nil {
			held = "outside day directories"
		} else if c := g.capture; c != nil && c.Problem != "" {
			held = "capture problem: " + c.Problem
		} else if c != nil && c.Held {
			held = "held back with its capture"
		}
		for _, file := range g.files {
			f := *file
			if o, ok := assumed[file]; ok {
				f.Outcome = o
			}
			s.Total++
			refused := f.State == StateConflict || f.Outcome == OutcomeConflict || f.Outcome == OutcomeFailed
			switch {
			case f.Outcome == OutcomeStored:
				s.Copied++
			case f.Outcome == OutcomeRecorded:
				s.Recorded++
			case f.atTarget():
				s.Matched++
			case !refused && len(f.Elsewhere) > 0:
				s.Elsewhere++
			default:
				why := cmp.Or(f.Err, held)
				if f.Err == "" && (f.State == StateConflict || why == "" && f.Selected) {
					why = string(f.State)
				}
				why = cmp.Or(why, "not selected")
				if len(f.Elsewhere) > 0 {
					why += "; same content at " + strings.Join(f.Elsewhere, ", ")
				}
				s.NotInArchive = append(s.NotInArchive, f.Source+": "+why)
			}
		}
	}
	slices.Sort(s.NotInArchive)
	return s
}

// Transfer sends the selected files, one at a time, and sets their Outcome. A refused or
// failed file is recorded in the plan; an error means that the transfer stopped early.
func Transfer(ctx context.Context, card *Card, t Target, p *Plan, pr Progress) error {
	if pr == nil {
		pr = func(string, int64, int64) {}
	}
	started := time.Now().UTC().Truncate(time.Second)
	done, total := int64(0), p.Bytes()
	var day *PlanDay // the last one ensured
	var dayErr error
	defer p.markPartial()
	for _, g := range p.groups() {
		if g.day == nil || !slices.ContainsFunc(g.files, func(f *PlanFile) bool { return f.Selected }) {
			continue
		}
		c := g.capture
		if c == nil { // a single file lists itself as seen only if it exists
			c = &PlanCapture{}
			if g.files[0].State == StateUnknown {
				c.archived = []string{g.files[0].Name}
			}
		}
		// Every card file is checked again before one is published, the matched ones too.
		for _, f := range g.files {
			if f.Err == "" && f.State != StateConflict {
				if file, err := card.open(*f); err != nil {
					f.Outcome, f.Err = OutcomeFailed, err.Error()
				} else {
					file.Close()
				}
			}
			c.Held = c.Held || f.Err != "" || f.State == StateConflict
		}
		seen := slices.Clone(c.archived)
		// Unknown files are settled before anything new is published.
		for _, unknown := range []bool{true, false} {
			for _, f := range g.files {
				if !f.Selected || (f.State == StateUnknown) != unknown {
					continue
				}
				switch {
				case f.sends(c.Held):
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if day != g.day {
						day = g.day
						_, dayErr = t.EnsureDay(ctx, pics.DaySpec{
							Collection: p.Collection, CollectionTitle: p.Title,
							Name: day.Name, Date: day.Date, Description: day.Description,
						})
						if errors.Is(dayErr, ErrIndex) { // the day is there
							p.Problems = append(p.Problems, pics.Problem{Path: p.Collection + "/" + day.Name, Text: dayErr.Error()})
							dayErr = nil
						}
					}
					u := Upload{
						Path:   p.Collection + "/" + day.Name + "/" + f.Name,
						Origin: pics.Origin{Import: started, Source: day.Source, Device: day.Device},
						Seen:   slices.Sorted(slices.Values(seen)),
					}
					size := f.Size // its part of the progress total
					if f.State == StateUnknown {
						size = 0
					}
					res, err := PutResult{}, dayErr
					if err == nil {
						res, err = card.upload(ctx, t, u, f, func(n int64) { pr(f.Source, done+min(n, size), total) })
					}
					done += size
					pr(f.Source, done, total)
					if err == nil {
						f.Outcome = Outcome(res.Result)
						if !slices.Contains(seen, f.Name) {
							seen = append(seen, f.Name)
						}
						if res.Warning != "" {
							p.Problems = append(p.Problems, pics.Problem{Path: u.Path, Text: res.Warning})
						}
						continue
					}
					c.Held = true
					f.Outcome, f.Err = OutcomeFailed, err.Error()
					if errors.Is(err, ErrLost) {
						f.Err = "not confirmed, compare again: " + f.Err
					}
					if errors.Is(err, pics.ErrConflict) {
						f.Outcome = OutcomeConflict
					}
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if errors.Is(err, ErrLost) || dayErr != nil && !refused(dayErr) {
						return err
					}
				case f.State == StateConflict:
					f.Outcome = OutcomeConflict
				case f.Err != "":
					f.Outcome = OutcomeFailed
				default:
					f.Outcome = OutcomeHeld
				}
			}
		}
	}
	return ctx.Err()
}

// upload reads f for its digest, unless Compare did, and sends it.
func (c *Card) upload(ctx context.Context, t Target, u Upload, f *PlanFile, tick func(int64)) (res PutResult, err error) {
	if f.Digest == "" {
		if f.Digest, err = c.hash(ctx, *f, func(int64) {}); err != nil {
			return res, err
		}
	}
	file, err := c.open(*f)
	if err != nil {
		return res, err
	}
	defer file.Close()
	u.Size, u.Digest = f.Size, f.Digest
	r := &cardReader{ctx: ctx, r: file, h: sha256.New(), size: f.Size, tick: tick}
	res, err = t.Put(ctx, u, r)
	// A target that answered without reading the body needs no more: open has just checked the file.
	if (r.n > f.Size || r.n == f.Size && r.digest() != f.Digest) && !errors.Is(err, ErrLost) {
		err = errSourceChanged
	}
	return res, err
}

// refused reports that the target answered with one of the domain's errors.
func refused(err error) bool {
	kinds := []error{pics.ErrNotFound, pics.ErrConflict, pics.ErrMalformed, pics.ErrLocked, pics.ErrMismatch, pics.ErrInvalid}
	return slices.ContainsFunc(kinds, func(kind error) bool { return errors.Is(err, kind) })
}
