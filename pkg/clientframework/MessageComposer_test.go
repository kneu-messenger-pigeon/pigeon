package clientframework

import (
	"bytes"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"github.com/stretchr/testify/assert"
	"strconv"
	"strings"
	"testing"
	"text/template"
	"time"
)

var composeTestStudentData = models.StudentMessageData{
	NamePrefix: "Пане",
	Name:       "Микита",
}

func TestMessageComposer_ComposeWelcomeAnonymousMessage(t *testing.T) {
	t.Run("simple", func(t *testing.T) {
		var composer MessageComposerInterface
		composer = NewMessageComposer(MessageComposerConfig{})

		authUrl := "https://example.com/auth"

		messageData := models.WelcomeAnonymousMessageData{
			AuthUrl:  authUrl,
			ExpireAt: time.Date(2024, 5, 15, 16, 25, 0, 0, time.Local),
		}

		err, message := composer.ComposeWelcomeAnonymousMessage(messageData)

		assert.NoError(t, err)
		assert.Contains(t, message, authUrl)
		assert.Contains(t, message, "до 16:25")
	})
}

func TestMessageComposer_ComposeWelcomeAuthorizedMessage(t *testing.T) {
	t.Run("simple", func(t *testing.T) {
		composer := NewMessageComposer(MessageComposerConfig{})

		messageData := models.UserAuthorizedMessageData{
			StudentMessageData: composeTestStudentData,
		}

		err, message := composer.ComposeWelcomeAuthorizedMessage(messageData)
		assert.NoError(t, err)
		assert.Contains(t, message, messageData.NamePrefix)
		assert.Contains(t, message, messageData.Name)
	})
}

func TestMessageComposer_ComposeDisciplinesListMessage(t *testing.T) {
	t.Run("simple", func(t *testing.T) {
		disciplines := scoreapi.DisciplineScoreResults{
			{
				Discipline: scoreapi.Discipline{
					Id:   110,
					Name: "Наноекономіка",
				},
				ScoreRating: scoreapi.ScoreRating{
					Total:         30,
					MinTotal:      20,
					MaxTotal:      40,
					Rating:        7,
					StudentsCount: 12,
				},
				Scores: []scoreapi.Score{},
			},
			{
				Discipline: scoreapi.Discipline{
					Id:   220,
					Name: "Культура кави у бізнесі",
				},
				ScoreRating: scoreapi.ScoreRating{
					Total:         18,
					MinTotal:      16,
					MaxTotal:      19,
					Rating:        1,
					StudentsCount: 8,
				},
				Scores: []scoreapi.Score{},
			},
		}

		messageData := models.DisciplinesListMessageData{
			StudentMessageData: composeTestStudentData,
			Disciplines:        disciplines,
			SupportInfo:        "Some support info",
		}

		composer := NewMessageComposer(MessageComposerConfig{})
		err, message := composer.ComposeDisciplinesListMessage(messageData)
		assert.NoError(t, err)
		assert.Contains(t, message, messageData.NamePrefix)
		assert.Contains(t, message, messageData.Name)

		for _, discipline := range disciplines {
			assert.Contains(t, message, discipline.Discipline.Name)
			assert.Contains(t, message, _formatFloat(discipline.ScoreRating.Total))
			assert.Contains(t, message, strconv.Itoa(discipline.ScoreRating.Rating))
			assert.Contains(t, message, strconv.Itoa(discipline.ScoreRating.StudentsCount))
		}

		assert.Contains(t, message, "офіційному журналі успішності КНЕУ")
		assert.Contains(t, message, "https://cutt.ly/Dekanat")
		assert.Contains(t, message, "Some support info")
	})
}

func TestMessageComposer_ComposeDisciplineScoresMessage(t *testing.T) {
	t.Run("simple", func(t *testing.T) {
		discipline := scoreapi.DisciplineScoreResult{
			Discipline: scoreapi.Discipline{
				Id:   110,
				Name: "Наноекономіка",
			},
			ScoreRating: scoreapi.ScoreRating{
				Total:         41,
				MinTotal:      8,
				MaxTotal:      48,
				Rating:        7,
				StudentsCount: 12,
			},
			Scores: []scoreapi.Score{
				{
					Lesson: scoreapi.Lesson{
						Id:   451,
						Date: time.Date(2023, 5, 15, 0, 0, 0, 0, time.Local),
						Type: scoreapi.LessonType{
							Id:        20,
							ShortName: "Лек",
							LongName:  "Лекція",
						},
					},
					FirstScore:  floatPointer(3),
					SecondScore: nil,
					IsAbsent:    false,
				},
				{
					Lesson: scoreapi.Lesson{
						Id:   453,
						Date: time.Date(2023, 5, 18, 0, 0, 0, 0, time.Local),
						Type: scoreapi.LessonType{
							Id:        25,
							ShortName: "Сем",
							LongName:  "Семінар",
						},
					},
					FirstScore:  nil,
					SecondScore: nil,
					IsAbsent:    true,
				},
				{
					Lesson: scoreapi.Lesson{
						Id:   453,
						Date: time.Date(2023, 5, 18, 0, 0, 0, 0, time.Local),
						Type: scoreapi.LessonType{
							Id:        25,
							ShortName: "Сем",
							LongName:  "Семінар",
						},
					},
					FirstScore:  nil,
					SecondScore: floatPointer(6),
					IsAbsent:    true,
				},
				{
					Lesson: scoreapi.Lesson{
						Id:   453,
						Date: time.Date(2023, 5, 19, 0, 0, 0, 0, time.Local),
						Type: scoreapi.LessonType{
							Id:        25,
							ShortName: "Лаб",
							LongName:  "Лабороторна робота",
						},
					},
					FirstScore:  nil,
					SecondScore: nil,
					IsAbsent:    false,
				},
				{
					Lesson: scoreapi.Lesson{
						Id:   456,
						Date: time.Date(2023, 5, 20, 0, 0, 0, 0, time.Local),
						Type: scoreapi.LessonType{
							Id:        28,
							ShortName: "Реф",
							LongName:  "Реферат",
						},
					},
					FirstScore:  floatPointer(2),
					SecondScore: floatPointer(1),
					IsAbsent:    false,
				},
			},
		}

		messageData := models.DisciplinesScoresMessageData{
			StudentMessageData: composeTestStudentData,
			Discipline:         discipline,
		}

		composer := NewMessageComposer(MessageComposerConfig{})
		err, message := composer.ComposeDisciplineScoresMessage(messageData)

		assert.NoError(t, err)
		assert.Contains(t, message, discipline.Discipline.Name)
		assert.Contains(t, message, _formatFloat(discipline.ScoreRating.MinTotal))
		assert.Contains(t, message, _formatFloat(discipline.ScoreRating.MaxTotal))

		assert.Equal(t, 1, strings.Count(message, "15.05.2023"))
		assert.Equal(t, 2, strings.Count(message, "18.05.2023"))
		assert.Equal(t, 1, strings.Count(message, "19.05.2023"))
		assert.Equal(t, 1, strings.Count(message, "20.05.2023"))

		assert.Equal(t, 1, strings.Count(message, "*3*"))
		assert.Equal(t, 1, strings.Count(message, "*пропуск*"))
		assert.Equal(t, 1, strings.Count(message, "*6*"))
		assert.Equal(t, 1, strings.Count(message, "*0*"))
		assert.Equal(t, 1, strings.Count(message, "*2 та 1*"))

		for _, score := range discipline.Scores {
			assert.Contains(t, message, score.Lesson.Type.LongName)
		}
	})
}

func TestMessageComposer_ComposeScoreChanged(t *testing.T) {
	discipline := scoreapi.Discipline{
		Id:   110,
		Name: "Наноекономіка",
	}

	t.Run("created_score", func(t *testing.T) {
		composer := NewMessageComposer(MessageComposerConfig{})

		messageData := models.ScoreChangedMessageData{
			Discipline: discipline,
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   456,
					Date: time.Date(2023, 5, 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        28,
						ShortName: "Реф",
						LongName:  "Реферат",
					},
				},
				FirstScore:  floatPointer(5.5),
				SecondScore: floatPointer(1),
				IsAbsent:    false,
			},
			Previous: scoreapi.Score{},
		}

		err, message := composer.ComposeScoreChanged(messageData)

		assert.NoError(t, err)
		assert.Equal(t, "Новий запис: Наноекономіка, заняття 12.05.2023 _Реферат_: 5.5 та 1", message)
	})

	t.Run("deleted_score", func(t *testing.T) {
		composer := NewMessageComposer(MessageComposerConfig{})

		messageData := models.ScoreChangedMessageData{
			Discipline: discipline,
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   456,
					Date: time.Date(2023, 5, 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        28,
						ShortName: "Реф",
						LongName:  "Реферат",
					},
				},
			},
			Previous: scoreapi.Score{
				FirstScore: floatPointer(1.5),
				IsAbsent:   false,
			},
		}
		err, message := composer.ComposeScoreChanged(messageData)

		assert.NoError(t, err)
		assert.Equal(t, "Видалено запис: Наноекономіка, заняття 12.05.2023 _Реферат_: ~1.5~", message)
	})

	t.Run("changed_score", func(t *testing.T) {
		composer := NewMessageComposer(MessageComposerConfig{})

		messageData := models.ScoreChangedMessageData{
			Discipline: discipline,
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   456,
					Date: time.Date(2023, 5, 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        28,
						ShortName: "Реф",
						LongName:  "Реферат",
					},
				},
				FirstScore:  floatPointer(5.5),
				SecondScore: floatPointer(1),
				IsAbsent:    false,
			},
			Previous: scoreapi.Score{
				FirstScore:  floatPointer(2.5),
				SecondScore: floatPointer(2.0),
			},
		}
		err, message := composer.ComposeScoreChanged(messageData)

		assert.NoError(t, err)
		assert.Equal(t, "Змінено запис: Наноекономіка, заняття 12.05.2023 _Реферат_: 5.5 та 1 (було ~2.5 та 2~)", message)
	})
}

func TestMessageComposer_ComposeLogoutFinishedMessage(t *testing.T) {
	t.Run("simple", func(t *testing.T) {
		composer := NewMessageComposer(MessageComposerConfig{})
		err, message := composer.ComposeLogoutFinishedMessage()

		assert.NoError(t, err)
		assert.Contains(t, message, "зупинено")
	})
}

func TestMessageComposer_ComposeLoginMessages(t *testing.T) {
	composer := NewMessageComposer(MessageComposerConfig{})

	err, message := composer.ComposeLoginNotFoundMessage()
	assert.NoError(t, err)
	assert.Equal(t, "Посилання для входу вже недійсне: минуло 30 хвилин або його вже використано. Щоб отримати нове, надішліть /start.", message)

	err, message = composer.ComposeLoginOfOtherChatMessage()
	assert.NoError(t, err)
	assert.True(t, strings.HasPrefix(message, "Посилання для входу отримано в іншому Telegram-акаунті"), message)
	assert.Contains(t, message, "хтось намагався отримати доступ до Ваших оцінок")
	assert.True(t, strings.HasSuffix(message, "надішліть /start."), message)
}

func TestNewMessageComposer_PostFilter(t *testing.T) {
	replacedString := "REPLACED"

	composer := NewMessageComposer(MessageComposerConfig{})
	composer.SetPostFilter(func(i string) string {
		return replacedString
	})

	err, actualMessage := composer.ComposeLogoutFinishedMessage()

	assert.NoError(t, err)
	assert.Equal(t, replacedString, actualMessage)
}

func TestMessageComposer_ValueEscaper(t *testing.T) {
	staticTextEscaper := strings.NewReplacer(".", `\.`, "(", `\(`, ")", `\)`)
	valueEscaper := strings.NewReplacer("|", `\|`, "_", `\_`, ".", `\.`, "(", `\(`, ")", `\)`)

	t.Run("values_escaped_once_and_separately_from_static_text", func(t *testing.T) {
		composer := NewMessageComposer(MessageComposerConfig{})
		composer.SetPostFilter(staticTextEscaper.Replace)
		composer.SetValueEscaper(valueEscaper.Replace)

		messageData := models.ScoreChangedMessageData{
			Discipline: scoreapi.Discipline{
				Id:   110,
				Name: "Іноземна мова | English (B2)",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   456,
					Date: time.Date(2023, 5, 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:       28,
						LongName: "Практ._заняття",
					},
				},
				FirstScore: floatPointer(5.5),
			},
			Previous: scoreapi.Score{
				FirstScore: floatPointer(2.5),
			},
		}

		err, message := composer.ComposeScoreChanged(messageData)

		assert.NoError(t, err)
		assert.Equal(
			t,
			`Змінено запис: Іноземна мова \| English \(B2\), заняття 12\.05\.2023 _Практ\.\_заняття_: 5\.5 \(було ~2\.5~\)`,
			message,
		)
	})

	t.Run("post_filter_does_not_receive_values", func(t *testing.T) {
		authUrl := "https://example.com/auth?a=b_c"
		var postFilterInput string

		composer := NewMessageComposer(MessageComposerConfig{})
		composer.SetPostFilter(func(text string) string {
			postFilterInput = text
			return staticTextEscaper.Replace(text)
		})
		composer.SetValueEscaper(valueEscaper.Replace)

		err, message := composer.ComposeWelcomeAnonymousMessage(models.WelcomeAnonymousMessageData{
			AuthUrl:  authUrl,
			ExpireAt: time.Date(2024, 5, 15, 16, 25, 0, 0, time.Local),
		})

		assert.NoError(t, err)
		assert.NotContains(t, postFilterInput, authUrl)
		assert.NotContains(t, postFilterInput, "16:25")
		assert.Contains(t, message, `[пройти авторизацію на сайті КНЕУ]\(https://example\.com/auth?a=b\_c\)`)
		assert.Contains(t, message, "до 16:25")
		assert.NotContains(t, message, valueStartMarker)
		assert.NotContains(t, message, valueEndMarker)
	})

	t.Run("invalid_placeholders_from_post_filter_are_dropped", func(t *testing.T) {
		composer := NewMessageComposer(MessageComposerConfig{})
		composer.SetPostFilter(func(text string) string {
			return text + "|" + valueStartMarker + "99" + valueEndMarker + "|" + valueStartMarker + "x" + valueEndMarker
		})

		err, message := composer.ComposeWelcomeAuthorizedMessage(models.UserAuthorizedMessageData{
			StudentMessageData: composeTestStudentData,
		})

		assert.NoError(t, err)
		assert.True(t, strings.HasSuffix(message, "||"), "message: %q", message)
		assert.Contains(t, message, composeTestStudentData.Name)
		assert.NotContains(t, message, valueStartMarker)
		assert.NotContains(t, message, valueEndMarker)
	})
}

func TestMarkTemplateActions(t *testing.T) {
	visibleMarkers := strings.NewReplacer(valueStartMarker, "<", valueEndMarker, ">")

	tpl := template.Must(
		template.New("test").
			Funcs(template.FuncMap{markValueFuncName: markTemplateValue}).
			Parse(
				`{{$name := .Name}}{{$name}}|{{if .Flag}}{{.Name}}{{else}}no{{end}}|` +
					`{{range .List}}{{.}}{{else}}empty{{end}}|{{with .Ptr}}{{.}}{{end}}|{{.Ptr}}|{{.Nil}}|static`,
			),
	)
	markTemplateActions(tpl.Tree.Root)

	data := struct {
		Name string
		Flag bool
		List []int
		Ptr  *float32
		Nil  *int
	}{
		Name: "Bob",
		Flag: true,
		List: []int{1, 2},
		Ptr:  floatPointer(1.5),
	}

	output := strings.Builder{}
	err := tpl.Execute(&output, data)

	assert.NoError(t, err)
	assert.Equal(t, "<Bob>|<Bob>|<1><2>|<1.5>|<1.5>|<>|static", visibleMarkers.Replace(output.String()))
}

func TestMarkTemplateValue(t *testing.T) {
	assert.Equal(t, valueStartMarker+"ab"+valueEndMarker, markTemplateValue("a"+valueStartMarker+"b"+valueEndMarker))
	assert.Equal(t, valueStartMarker+"7"+valueEndMarker, markTemplateValue(7))
	assert.Equal(t, valueStartMarker+valueEndMarker, markTemplateValue(nil))

	// pointer with String() / Error() method on pointer receiver is printed by the method, not dereferenced
	assert.Equal(t, valueStartMarker+"buffer"+valueEndMarker, markTemplateValue(bytes.NewBufferString("buffer")))
	assert.Equal(t, valueStartMarker+"some error"+valueEndMarker, markTemplateValue(errors.New("some error")))
}

func _formatFloat(v float32) string {
	return strconv.FormatFloat(float64(v), 'f', 0, 32)
}

func floatPointer(value float32) *float32 {
	return &value
}
