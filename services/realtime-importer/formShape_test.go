package main

import (
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/dekanatevents"
	"github.com/stretchr/testify/assert"
	"strings"
	"testing"
)

func TestFormShape(t *testing.T) {
	t.Run("Score edit form", func(t *testing.T) {
		message := dekanatevents.Message{
			Referer:        "https://dekanat.example.com/cgi-bin/teachers.cgi?sesID=00AB0000-0000-0000-0000-000CD0000AA0&n=4",
			FormHasChanges: true,
			Form: dekanatevents.Form{
				"n":                  "4",
				"sesID":              "00AB0000-0000-0000-0000-000CD0000AA0",
				"prti":               "999999",
				"prt":                "188619",
				"hlf":                "0",
				"d1":                 "18.12.2022",
				"st110030_1-999999":  "5",
				"st110054_1-999999":  "нб/нп",
				"st110054_2-999999":  "4.5",
				"st110055_1-999999":  "",
				"action":             "",
				"__custom1[23]":      "value",
				"name with spaces 7": "Шевченко",
			},
			FormPreviousValues: dekanatevents.PreviousValues{"st110054_2-999999": "3"},
		}

		shape := formShape(&message)

		assert.Equal(
			t,
			"n=4, action=, referer=dekanat.example.com/cgi-bin/teachers.cgi, hasChanges=true, changed=st#_#-#, "+
				"fields(13)=__custom#[#] action d# hlf n name?with?spaces?# prt prti sesID st#_#-#×4",
			shape,
		)

		for _, value := range message.Form {
			if len(value) > 1 {
				assert.NotContains(t, shape, value)
			}
		}
		assert.NotContains(t, shape, "00AB0000")
		assert.NotContains(t, shape, "110054")
	})

	t.Run("Form without n and action, nothing known about changes", func(t *testing.T) {
		message := dekanatevents.Message{
			Form: dekanatevents.Form{"prt": "193000", "grade": ""},
		}

		assert.Equal(t, "n=-, action=-, referer=-, hasChanges=false, changed=unknown, fields(2)=grade prt", formShape(&message))
	})

	t.Run("Nothing changed, empty form", func(t *testing.T) {
		message := dekanatevents.Message{
			Referer:            "not a url",
			Form:               dekanatevents.Form{},
			FormPreviousValues: dekanatevents.PreviousValues{},
		}

		assert.Equal(t, "n=-, action=-, referer=?, hasChanges=false, changed=none, fields(0)=none", formShape(&message))
	})

	t.Run("Values that do not look like Dekanat's are not shown", func(t *testing.T) {
		message := dekanatevents.Message{
			Form: dekanatevents.Form{"n": "4 secret", "action": "Insert"},
		}

		assert.Equal(t, "n=?, action=?, referer=-, hasChanges=false, changed=unknown, fields(2)=action n", formShape(&message))
	})

	t.Run("A forged message cannot break the line", func(t *testing.T) {
		longName := strings.Repeat("a", 100)
		message := dekanatevents.Message{
			Referer: "https://host.example.com/" + strings.Repeat("b", 100),
			Form: dekanatevents.Form{
				"line\nbreak": "",
				longName:      "",
			},
		}

		shape := formShape(&message)

		assert.NotContains(t, shape, "\n")
		assert.Contains(t, shape, "referer=host.example.com/"+strings.Repeat("b", 39)+"…,")
		assert.Contains(t, shape, "fields(2)="+strings.Repeat("a", 40)+"… line?break")

		message = dekanatevents.Message{Referer: "https://host.example.com/a%0Ab"}
		assert.Contains(t, formShape(&message), "referer=host.example.com/a?b,")

		message = dekanatevents.Message{Referer: "https://host\n.example.com/"}
		assert.Contains(t, formShape(&message), "referer=?,")
	})

	t.Run("Too many names", func(t *testing.T) {
		form := dekanatevents.Form{}
		for index := 0; index < shapeMaxNames+5; index++ {
			form[fmt.Sprintf("field_%c%c", 'a'+index/26, 'a'+index%26)] = ""
		}
		message := dekanatevents.Message{Form: form}

		shape := formShape(&message)

		assert.Contains(t, shape, "fields(45)=field_aa field_ab ")
		assert.True(t, strings.HasSuffix(shape, " field_bn +5 more"), shape)
	})
}
