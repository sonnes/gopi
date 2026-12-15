package agy

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
)

// warnMark starts the text of an upstream error of agy.
const warnMark = "⚠"

// day is the length of the unit d of a reset time.
const day = 24 * time.Hour

// now is the clock of the reset time. A test replaces it.
var now = time.Now

// resetIn matches the reset time of a quota error, such as "Resets in
// 4h15m36s" or "Resets in 2d3h". The first group is the days, and the
// second group is the rest, in the format of [time.ParseDuration]. The
// unit ms comes before m, because the first unit that matches wins.
var resetIn = regexp.MustCompile(`Resets in (?:(\d+)d)?((?:\d+(?:\.\d+)?(?:h|ms|m|s))*)`)

// checkTurn fails a turn whose reply is an upstream error of agy. agy
// writes such an error, such as a quota error, as one text block that
// starts with ⚠, and it ends the turn with end_turn. Two runs of
// 2026-12-14 got this text:
//
//	"\n⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 4h15m36s.\n"
//
// A text with a reset time gives an [*agent.LimitError]. Another text
// gives an error with the text of agy. A reply of the model that is one
// text block and starts with ⚠ also fails the turn.
func checkTurn(_ string, reply []ai.Content) error {
	if len(reply) != 1 {
		return nil
	}
	text, ok := reply[0].(ai.Text)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(text.Text)
	rest, warned := strings.CutPrefix(trimmed, warnMark)
	if !warned {
		return nil
	}
	msg := strings.TrimSpace(rest)
	at, ok := resetAt(msg, now())
	if ok {
		return &agent.LimitError{
			ResetAt: at,
			Text:    msg,
		}
	}
	return fmt.Errorf("%s: %s", cliName, msg)
}

// resetAt returns the reset time of the text of a quota error, from t,
// or false if the text has no reset time.
func resetAt(text string, t time.Time) (time.Time, bool) {
	m := resetIn.FindStringSubmatch(text)
	if m == nil || (m[1] == "" && m[2] == "") {
		return time.Time{}, false
	}
	var d time.Duration
	if m[1] != "" {
		days, err := strconv.Atoi(m[1])
		if err != nil {
			return time.Time{}, false
		}
		d = time.Duration(days) * day
	}
	if m[2] != "" {
		rest, err := time.ParseDuration(m[2])
		if err != nil {
			return time.Time{}, false
		}
		d += rest
	}
	return t.Add(d), true
}
