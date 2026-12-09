package main

import (
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const shapeMaxNames = 40
const shapeMaxLength = 40

var shapeDigitsRegexp = regexp.MustCompile(`[0-9]+`)
var shapeUnsafeNameRegexp = regexp.MustCompile(`[^A-Za-z#_.\-\[\]]`)
var shapeUnsafeHostRegexp = regexp.MustCompile(`[^A-Za-z0-9.\-:]`)
var shapeUnsafePathRegexp = regexp.MustCompile(`[^A-Za-z#_.\-/]`)
var shapeFormNumberRegexp = regexp.MustCompile(`^[0-9]{0,6}$`)
var shapeFormActionRegexp = regexp.MustCompile(`^[a-z_]{0,20}$`)

// formShape describes a message by the structure of its form, for the log of a message that failed to decode:
// which form it is, from which page, and the names of its fields, never their values, as these are the
// teacher's session id and the students' scores. Each run of digits in a name or in the path becomes #,
// so the score fields of the cells of a journal, st<student id>_<half>-<lesson id>, read as st#_#-#×25.
// The values of n and action are kept, since they say which form it is, but only when they look like
// what Dekanat puts there (a number, a word, or nothing); anything else reads as ?.
//
// Anyone can post to the capture Worker, so every part is cut to its safe characters: a name or a path
// can neither break the log line nor carry a value in.
func formShape(message *dekanatevents.Message) string {
	changed := "unknown"
	if message.FormPreviousValues != nil {
		changed = shapeNames(dekanatevents.Form(message.FormPreviousValues))
	}

	return fmt.Sprintf(
		"n=%s, action=%s, referer=%s, hasChanges=%t, changed=%s, fields(%d)=%s",
		shapeValue(message.Form, "n", shapeFormNumberRegexp),
		shapeValue(message.Form, "action", shapeFormActionRegexp),
		shapeReferer(message.Referer),
		message.FormHasChanges,
		changed,
		len(message.Form),
		shapeNames(message.Form),
	)
}

// shapeValue is the value of the field when it matches safeValue, "-" when the form has no such field, otherwise "?".
func shapeValue(form dekanatevents.Form, field string, safeValue *regexp.Regexp) string {
	value, exists := form[field]
	if !exists {
		return "-"
	}
	if safeValue.MatchString(value) {
		return value
	}
	return "?"
}

// shapeReferer is the host and the path of the page, without the query, where Dekanat passes the ids.
func shapeReferer(referer string) string {
	if referer == "" {
		return "-"
	}

	parsed, err := url.Parse(referer)
	if err != nil || parsed.Host == "" {
		return "?"
	}

	host := shapeCut(shapeUnsafeHostRegexp.ReplaceAllString(parsed.Host, "?"))
	return host + shapeCut(shapeMask(parsed.Path, shapeUnsafePathRegexp))
}

// shapeNames lists the masked names of the fields, sorted, each with the number of fields it stands for.
func shapeNames(form dekanatevents.Form) string {
	if len(form) == 0 {
		return "none"
	}

	counts := make(map[string]int, len(form))
	for name := range form {
		counts[shapeCut(shapeMask(name, shapeUnsafeNameRegexp))]++
	}

	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)

	more := 0
	if len(names) > shapeMaxNames {
		more = len(names) - shapeMaxNames
		names = names[:shapeMaxNames]
	}

	for index, name := range names {
		if counts[name] > 1 {
			names[index] = name + "×" + strconv.Itoa(counts[name])
		}
	}

	if more > 0 {
		names = append(names, fmt.Sprintf("+%d more", more))
	}

	return strings.Join(names, " ")
}

// shapeMask turns each run of digits into # and any character that unsafe matches into ?.
func shapeMask(value string, unsafe *regexp.Regexp) string {
	return unsafe.ReplaceAllString(shapeDigitsRegexp.ReplaceAllString(value, "#"), "?")
}

// shapeCut keeps the first shapeMaxLength characters, so that a long name or path does not fill the log line.
func shapeCut(value string) string {
	if len(value) > shapeMaxLength {
		return value[:shapeMaxLength] + "…"
	}
	return value
}
