package main

import (
	"github.com/kneu-messenger-pigeon/pigeon/services/realtime-importer/mocks"
	"testing"
)

func NewMockCurrentYearGetter(t *testing.T, currentYear int) CurrentYearWatcherInterface {
	currentYearWatcher := mocks.NewCurrentYearWatcherInterface(t)
	currentYearWatcher.On("GetYear").Return(currentYear)
	return currentYearWatcher
}
