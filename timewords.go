package main

import (
	"fmt"
	"math"
	"time"
)

// timeInWords humanizes a duration in the style of Rails' time_ago_in_words:
// "less than a minute", "1 minute", "15 minutes", "about 1 hour",
// "about 5 hours", "1 day", "3 days".
func timeInWords(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	mins := int(math.Round(d.Minutes()))
	switch {
	case mins < 1:
		return "less than a minute"
	case mins == 1:
		return "1 minute"
	case mins < 45:
		return fmt.Sprintf("%d minutes", mins)
	case mins < 90:
		return "about 1 hour"
	case mins < 1440: // < 24 h
		return fmt.Sprintf("about %d hours", int(math.Round(d.Hours())))
	case mins < 2520: // < ~1.75 days
		return "1 day"
	default:
		return fmt.Sprintf("%d days", int(math.Round(d.Hours()/24)))
	}
}
