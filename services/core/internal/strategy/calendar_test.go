package strategy

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestLatestDue(t *testing.T) {
	for _, c := range []struct {
		frequency string
		day       int
		today     string
		want      string
	}{
		{Monthly, 5, "2026-11-05", "2026-11-05"},
		{Monthly, 5, "2026-11-04", "2026-10-05"},
		{Monthly, 28, "2026-03-01", "2026-02-28"},
		{Weekly, 1, "2026-11-16", "2026-11-16"}, // segunda
		{Weekly, 1, "2026-11-17", "2026-11-16"},
		{Weekly, 7, "2026-11-17", "2026-11-15"}, // domingo anterior
	} {
		got := LatestDue(c.frequency, c.day, day(c.today)).Format(time.DateOnly)
		assert.Equal(t, c.want, got, "%s dia %d em %s", c.frequency, c.day, c.today)
	}
}

func TestNextDue(t *testing.T) {
	for _, c := range []struct {
		frequency string
		day       int
		after     string
		want      string
	}{
		{Monthly, 5, "2026-11-04", "2026-11-05"},
		{Monthly, 5, "2026-11-05", "2026-12-05"},
		{Monthly, 5, "2026-12-31", "2027-01-05"},
		{Weekly, 1, "2026-11-16", "2026-11-23"},
		{Weekly, 3, "2026-11-16", "2026-11-18"},
	} {
		got := NextDue(c.frequency, c.day, day(c.after)).Format(time.DateOnly)
		assert.Equal(t, c.want, got, "%s dia %d depois de %s", c.frequency, c.day, c.after)
	}
}
