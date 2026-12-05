package clientframework

import "github.com/kneu-messenger-pigeon/pigeon/pkg/clientframework/models"

type ScoreChangedMessageIdStorageInterface interface {
	Set(studentId uint, lessonId uint, chatId string, messageId string)
	GetAll(studentId uint, lessonId uint) models.ScoreChangedMessageMap
}
