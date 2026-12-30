package filebackup

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

// Kept are the files stored already, where the backups are kept.
type Kept struct {
	all  []name // in order
	seen []bool // which of them the backup being made lists
}

// ReadKept reads their names, a line each, as `rclone lsf` or find print
// them.
func ReadKept(r io.Reader) (*Kept, error) {
	k := &Kept{}
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		if n, ok := parseName(lines.Text()); ok {
			k.all = append(k.all, n)
		}
	}
	slices.SortFunc(k.all, name.compare)
	k.seen = make([]bool, len(k.all))
	return k, lines.Err()
}

// list says whether a file is kept, and notes that a backup lists it.
func (k *Kept) list(n name) bool {
	if k == nil {
		return false
	}
	i, ok := slices.BinarySearchFunc(k.all, n, name.compare)
	if ok {
		k.seen[i] = true
	}
	return ok
}

// Gone are the kept files that the app no longer has, and the day of the
// first backup without them. One can be deleted once every backup from
// before that day has been.
type Gone map[name]time.Time

// ReadGone reads what Write wrote.
func ReadGone(r io.Reader) (Gone, error) {
	g := Gone{}
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		file, day, _ := strings.Cut(lines.Text(), " ")
		n, ok := parseName(file)
		since, err := time.Parse(time.DateOnly, day)
		if !ok || err != nil {
			return nil, fmt.Errorf("%q isn't a file and a day", lines.Text())
		}
		g[n] = since
	}
	return g, lines.Err()
}

// Write writes a line for each: the file and the day.
func (g Gone) Write(w io.Writer) error {
	for _, n := range slices.SortedFunc(maps.Keys(g), name.compare) {
		if _, err := fmt.Fprintln(w, n, g[n].Format(time.DateOnly)); err != nil {
			return err
		}
	}
	return nil
}

// After is what is gone after this backup, given what was gone before it, and
// which of those files no backup has any more when each is kept for days (0:
// for good). Two days more, since a backup is deleted some hours after its
// time is up.
func (k *Kept) After(before Gone, now time.Time, days int) (gone Gone, expired []string) {
	gone = Gone{}
	today := now.UTC().Truncate(24 * time.Hour)
	for i, n := range k.all {
		if k.seen[i] {
			continue
		}
		since, ok := before[n]
		if !ok || since.After(today) {
			since = today
		}
		if days > 0 && !since.AddDate(0, 0, days+2).After(today) {
			expired = append(expired, n.String())
			continue
		}
		gone[n] = since
	}
	return gone, expired
}
