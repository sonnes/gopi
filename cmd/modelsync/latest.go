package main

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// dateSuffix matches a snapshot date at the end of an ID, such as
// "-20251001", "-1017", "-08-2024", or "-2025-10-01".
var dateSuffix = regexp.MustCompile(`[-_@](\d{8}|\d{4}|\d{2}-\d{4}|\d{4}-\d{2}-\d{2})$`)

// versionPart matches a part of an ID that is a version: an optional
// prefix of letters, then numbers that ".", or "p" between digits,
// separate. Examples are "4.8", "v4p1", "k3", and "qwen3p8".
var versionPart = regexp.MustCompile(`^([a-z]*?)v?(\d+(?:[.p]\d+)*)$`)

// numberPart matches a part that is only a number, such as the second
// "5" of "claude-opus-5-5".
var numberPart = regexp.MustCompile(`^\d+$`)

// version is the version of a model ID.
type version struct {
	// numbers holds the numbers of each version of the ID, in order.
	numbers []int
	// date is the snapshot date of the ID as a number, or [undated].
	date int
}

// undated is the date of an ID with no snapshot date. The undated ID of
// a version is newer than each of its snapshots, so it sorts after each
// date.
const undated = 1 << 62

// versioned reports whether the ID has a version number or a snapshot
// date. An ID with neither, such as an alias, has no family to compare.
func (v version) versioned() bool {
	return v.numbers != nil || v.date != undated
}

// compare returns -1, 0, or 1 when v is older, the same, or newer than
// w. The numbers decide first, and the date decides a tie.
func (v version) compare(w version) int {
	if c := slices.Compare(v.numbers, w.numbers); c != 0 {
		return c
	}
	return cmp.Compare(v.date, w.date)
}

// parseVersion returns the family and the version of id. The family is
// id with each version as "#" and with no snapshot date. A part that
// ends with a size, such as "120b" or "a3b", stays in the family. An ID with no version has no numbers and the date [undated].
func parseVersion(id string) (string, version) {
	base := id
	date := undated
	if loc := dateSuffix.FindStringSubmatchIndex(id); loc != nil {
		base = id[:loc[0]]
		date = parseDate(id[loc[2]:loc[3]])
	}

	var family strings.Builder
	var numbers []int
	inVersion := false
	start := 0
	// sep is the separator before the current part. It goes into the
	// family only with a part that goes into the family, so the "-"
	// before the "8" of "4-8" does not.
	sep := ""
	for i := 0; i <= len(base); i++ {
		if i < len(base) && !strings.ContainsRune("-/:_", rune(base[i])) {
			continue
		}
		part := base[start:i]
		switch {
		case inVersion && numberPart.MatchString(part):
			n, _ := strconv.Atoi(part)
			numbers = append(numbers, n)
		case versionPart.MatchString(part):
			m := versionPart.FindStringSubmatch(part)
			family.WriteString(sep)
			family.WriteString(m[1])
			family.WriteString("#")
			for n := range strings.FieldsFuncSeq(m[2], func(r rune) bool { return r == '.' || r == 'p' }) {
				v, _ := strconv.Atoi(n)
				numbers = append(numbers, v)
			}
			inVersion = true
		default:
			family.WriteString(sep)
			family.WriteString(part)
			inVersion = false
		}
		if i < len(base) {
			sep = base[i : i+1]
		}
		start = i + 1
	}
	return family.String(), version{numbers: numbers, date: date}
}

// parseDate returns a snapshot date as a number that sorts in time
// order. A month and a year, such as "08-2024", become 202408.
func parseDate(s string) int {
	month, year, ok := strings.Cut(s, "-")
	monthFirst := ok && len(month) == 2
	if monthFirst {
		s = year + month
	}
	d, _ := strconv.Atoi(strings.ReplaceAll(s, "-", ""))
	return d
}

// stale returns the IDs of ids that are not the latest of their family,
// in the order of ids. An ID with no version is never stale. keep is
// never stale, so the default of an entry stays.
func stale(ids []string, keep string) []string {
	type best struct {
		id      string
		version version
	}
	latest := make(map[string]best)
	for _, id := range ids {
		family, v := parseVersion(id)
		if !v.versioned() {
			continue
		}
		b, ok := latest[family]
		if !ok || v.compare(b.version) > 0 {
			latest[family] = best{id, v}
		}
	}
	var out []string
	for _, id := range ids {
		family, v := parseVersion(id)
		if !v.versioned() || id == keep {
			continue
		}
		if latest[family].id != id {
			out = append(out, id)
		}
	}
	return out
}
