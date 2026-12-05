package models

import (
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"time"
)

type WelcomeAnonymousMessageData struct {
	AuthUrl  string
	ExpireAt time.Time
}

type StudentMessageData struct {
	NamePrefix string
	Name       string
}

type UserAuthorizedMessageData struct {
	StudentMessageData
}

type DisciplinesListMessageData struct {
	StudentMessageData
	Disciplines scoreapi.DisciplineScoreResults
	SupportInfo string
}

type DisciplinesScoresMessageData struct {
	StudentMessageData
	Discipline scoreapi.DisciplineScoreResult
}

type ScoreChangedMessageData struct {
	scoreapi.Discipline
	scoreapi.Score
	Previous scoreapi.Score
}

var studentNamePrefixMap = map[Student_GenderType]string{
	Student_FEMALE:  "Пані",
	Student_MALE:    "Пане",
	Student_UNKNOWN: "Пане",
}

func NewStudentMessageData(student *Student) StudentMessageData {
	return StudentMessageData{
		NamePrefix: studentNamePrefixMap[student.Gender],
		Name:       student.FirstName,
	}
}
