package web

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

func ago(t time.Time) string {
	d := time.Since(t)
	unit, n := "Day", int(d.Hours()/24)
	switch {
	case d < time.Hour:
		unit, n = "Minute", max(1, int(d.Minutes()))
	case d < 24*time.Hour:
		unit, n = "Hour", int(d.Hours())
	case n >= 365:
		unit, n = "Year", n/365
	}
	return plural(n, unit) + " Ago"
}

func plural(n int, unit string) string {
	if n != 1 {
		unit += "s"
	}
	return thousands(n) + " " + unit
}

func thousands(n int) string {
	digits := strconv.Itoa(n)
	for i := len(digits) - 3; i > 0 && digits[i-1] != '-'; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// capital is a setting's name or value as a label.
func capital(word string) string { return strings.ToUpper(word[:1]) + word[1:] }

// local is where this app serves media held with Redlib's full address.
func local(address string) string {
	link, err := url.Parse(address)
	if err != nil || address == "" {
		return ""
	}
	return "/media" + link.RequestURI()
}
