package clientframework

import (
	"bytes"
	"embed"
	_ "embed"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"text/template/parse"
	"time"
)

//go:embed templates/*.md
var templates embed.FS

// Every value printed by a template action ({{...}}) is wrapped into these markers
// (Unicode private use area chars), so it can be told apart from the static template text.
const (
	valueStartMarker = "\uE000"
	valueEndMarker   = "\uE001"
)

// markValueFuncName is the template function appended to the pipeline of every template action.
const markValueFuncName = "markTemplateValue"

var markedValueRegexp = regexp.MustCompile(valueStartMarker + "([^" + valueStartMarker + valueEndMarker + "]*)" + valueEndMarker)

var valueMarkersRemover = strings.NewReplacer(valueStartMarker, "", valueEndMarker, "")

type MessageComposer struct {
	templates    *template.Template
	postFilter   func(string) string
	valueEscaper func(string) string
}

type MessageComposerConfig struct {
}

func NewMessageComposer(config MessageComposerConfig) *MessageComposer {
	composer := &MessageComposer{}

	composer.templates = template.Must(
		template.New("").
			Funcs(composer.getFunctionMap()).
			ParseFS(templates, "templates/*.md"),
	)

	for _, tpl := range composer.templates.Templates() {
		if tpl.Tree != nil {
			markTemplateActions(tpl.Tree.Root)
		}
	}

	composer.postFilter = noopFilter
	composer.valueEscaper = noopFilter

	return composer
}

// SetPostFilter sets the filter for the static text of templates (e.g. markup escaping).
// Values printed by template actions are not passed to the filter:
// they are replaced with placeholders while the filter runs, and escaped with the value escaper afterwards.
func (composer *MessageComposer) SetPostFilter(filter func(string) string) {
	composer.postFilter = filter
}

// SetValueEscaper sets the escaper for values printed by template actions (discipline names, scores, etc.).
// Values are plain text, so the escaper should escape every markup char.
func (composer *MessageComposer) SetValueEscaper(escaper func(string) string) {
	composer.valueEscaper = escaper
}

func (composer *MessageComposer) ComposeWelcomeAnonymousMessage(messageData models.WelcomeAnonymousMessageData) (error, string) {
	return composer.compose("WelcomeAnonymous.md", messageData)
}

func (composer *MessageComposer) ComposeWelcomeAuthorizedMessage(messageData models.UserAuthorizedMessageData) (error, string) {
	return composer.compose("WelcomeAuthorized.md", messageData)
}

func (composer *MessageComposer) ComposeDisciplinesListMessage(messageData models.DisciplinesListMessageData) (error, string) {
	return composer.compose("DisciplinesList.md", messageData)
}

func (composer *MessageComposer) ComposeDisciplineScoresMessage(messageData models.DisciplinesScoresMessageData) (error, string) {
	return composer.compose("DisciplineScores.md", messageData)
}

func (composer *MessageComposer) ComposeScoreChanged(messageData models.ScoreChangedMessageData) (error, string) {
	if messageData.Previous.IsDeleted() {
		return composer.compose("ScoreChanged_created.md", messageData)
	} else if messageData.IsDeleted() {
		return composer.compose("ScoreChanged_deleted.md", messageData)
	} else {
		return composer.compose("ScoreChanged_changed.md", messageData)
	}
}

func (composer *MessageComposer) ComposeLogoutFinishedMessage() (error, string) {
	return composer.compose("LogoutFinished.md", nil)
}

// ComposeLoginNotFoundMessage answers a confirmation code for which no login waits.
func (composer *MessageComposer) ComposeLoginNotFoundMessage() (error, string) {
	return composer.compose("LoginNotFound.md", nil)
}

// ComposeLoginOfOtherChatMessage answers a confirmation code sent from a chat that did not ask for the login.
func (composer *MessageComposer) ComposeLoginOfOtherChatMessage() (error, string) {
	return composer.compose("LoginOfOtherChat.md", nil)
}

func (composer *MessageComposer) compose(name string, data any) (error, string) {
	output := bytes.Buffer{}
	err := composer.templates.ExecuteTemplate(&output, name, data)

	// replace values with index placeholders, so the post filter processes only the static template text
	var values []string
	text := markedValueRegexp.ReplaceAllStringFunc(output.String(), func(markedValue string) string {
		values = append(values, unwrapMarkedValue(markedValue))
		return valueStartMarker + strconv.Itoa(len(values)-1) + valueEndMarker
	})

	text = composer.postFilter(text)

	text = markedValueRegexp.ReplaceAllStringFunc(text, func(placeholder string) string {
		index, indexErr := strconv.Atoi(unwrapMarkedValue(placeholder))
		if indexErr != nil || index < 0 || index >= len(values) {
			return ""
		}
		return composer.valueEscaper(values[index])
	})

	return err, text
}

func (composer *MessageComposer) getFunctionMap() template.FuncMap {
	return template.FuncMap{
		markValueFuncName: markTemplateValue,

		"renderScore": composer.renderScore,

		"incr": func(a int) int {
			return a + 1
		},

		"date": func(date time.Time) string {
			return date.Format("02.01.2006")
		},
	}
}

func (composer *MessageComposer) renderScore(score scoreapi.Score) string {
	if score.FirstScore != nil && score.SecondScore != nil {
		return composer.formatScore(score.FirstScore) + " та " + composer.formatScore(score.SecondScore)

	} else if score.FirstScore != nil {
		return composer.formatScore(score.FirstScore)

	} else if score.SecondScore != nil {
		return composer.formatScore(score.SecondScore)

	} else if score.IsAbsent {
		return "пропуск"

	} else {
		return "0"
	}
}

func (composer *MessageComposer) formatScore(score *float32) string {
	return strconv.FormatFloat(float64(*score), 'f', -1, 32)
}

func noopFilter(input string) string {
	return input
}

// markTemplateActions appends markValueFuncName to the pipeline of every action which prints a value
// (the same way as html/template appends its escapers), so templates do not need to call it explicitly.
func markTemplateActions(node parse.Node) {
	switch node := node.(type) {
	case *parse.ListNode:
		if node != nil {
			for _, child := range node.Nodes {
				markTemplateActions(child)
			}
		}

	case *parse.ActionNode:
		// action with variable declaration or assignment, e.g. {{$x := .Name}}, prints nothing
		if len(node.Pipe.Decl) == 0 {
			node.Pipe.Cmds = append(node.Pipe.Cmds, &parse.CommandNode{
				NodeType: parse.NodeCommand,
				Pos:      node.Pos,
				Args:     []parse.Node{parse.NewIdentifier(markValueFuncName).SetPos(node.Pos)},
			})
		}

	case *parse.IfNode:
		markTemplateActions(node.List)
		markTemplateActions(node.ElseList)

	case *parse.RangeNode:
		markTemplateActions(node.List)
		markTemplateActions(node.ElseList)

	case *parse.WithNode:
		markTemplateActions(node.List)
		markTemplateActions(node.ElseList)
	}
}

func markTemplateValue(value any) string {
	return valueStartMarker + valueMarkersRemover.Replace(stringifyTemplateValue(value)) + valueEndMarker
}

// stringifyTemplateValue prints value the same way as text/template does: pointers are dereferenced
func stringifyTemplateValue(value any) string {
	switch value.(type) {
	case nil:
		return ""
	case fmt.Stringer, error:
		return fmt.Sprint(value)
	}

	if reflected := reflect.ValueOf(value); reflected.Kind() == reflect.Pointer {
		if reflected.IsNil() {
			return ""
		}
		return stringifyTemplateValue(reflected.Elem().Interface())
	}

	return fmt.Sprint(value)
}

func unwrapMarkedValue(markedValue string) string {
	return markedValue[len(valueStartMarker) : len(markedValue)-len(valueEndMarker)]
}
