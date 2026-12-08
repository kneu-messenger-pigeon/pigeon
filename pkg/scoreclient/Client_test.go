package scoreclient

import (
	"errors"
	"fmt"
	"github.com/h2non/gock"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"github.com/stretchr/testify/assert"
	"testing"
	"time"
)

var host = "https://localhost:8080"
var studentId = uint32(999)
var disciplineId = 123
var lessonId = 245

func TestClient_GetStudentDisciplines(t *testing.T) {
	fastRetries(t)
	t.Run("success", func(t *testing.T) {
		expectedResult := scoreapi.DisciplineScoreResults{
			{
				Discipline: scoreapi.Discipline{
					Id:   100,
					Name: "Капітал!",
				},
				ScoreRating: scoreapi.ScoreRating{
					Total:         17,
					StudentsCount: 25,
					Rating:        8,
					MinTotal:      10,
					MaxTotal:      20,
				},
			},
			{
				Discipline: scoreapi.Discipline{
					Id:   110,
					Name: "Гроші та лихварство",
				},
				ScoreRating: scoreapi.ScoreRating{
					Total:         12,
					StudentsCount: 25,
					Rating:        12,
					MinTotal:      7,
					MaxTotal:      17,
				},
			},
		}

		gock.New(host).
			Get("/v1/students/999/disciplines").
			Reply(200).
			JSON(expectedResult)

		client := Client{
			Host: host,
		}

		actualResult, err := client.GetStudentDisciplines(studentId)
		assert.Equal(t, expectedResult, actualResult)
		assert.NoError(t, err)
		assert.False(t, gock.HasUnmatchedRequest())
		assert.True(t, gock.IsDone())
	})

	t.Run("error api", func(t *testing.T) {
		gock.New(host).
			Get("/v1/students/999/disciplines").
			Times(3).
			Reply(500).
			JSON(`{
				"error": "Test error description"
			}`)

		client := Client{
			Host: host,
		}

		actualResult, err := client.GetStudentDisciplines(studentId)

		assert.Error(t, err)
		assert.Equal(t, "API error: Test error description", err.Error())
		assert.Empty(t, actualResult)
		assert.True(t, gock.IsDone())
	})

	t.Run("error http", func(t *testing.T) {
		gock.New(host).
			Get("/v1/students/999/disciplines").
			Times(3).
			Reply(500)

		client := Client{
			Host: host,
		}

		actualResult, err := client.GetStudentDisciplines(studentId)

		assert.Error(t, err)
		assert.Equal(t, "Receive http code: 500", err.Error())
		assert.Empty(t, actualResult)
		assert.True(t, gock.IsDone())
	})
}

func TestClient_GetStudentDiscipline(t *testing.T) {
	fastRetries(t)
	t.Run("success", func(t *testing.T) {
		expectedResult := scoreapi.DisciplineScoreResult{
			Discipline: scoreapi.Discipline{
				Id:   199,
				Name: "Капітал!",
			},
			ScoreRating: scoreapi.ScoreRating{
				Total:         17,
				StudentsCount: 25,
				Rating:        8,
				MinTotal:      10,
				MaxTotal:      20,
			},
			Scores: []scoreapi.Score{
				{
					Lesson: scoreapi.Lesson{
						Id:   lessonId,
						Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
						Type: scoreapi.LessonType{
							Id:        5,
							ShortName: "МК",
							LongName:  "Модульний контроль.",
						},
					},
					FirstScore:  floatPointer(4.5),
					SecondScore: nil,
					IsAbsent:    true,
				},
			},
		}

		gock.New(host).
			Get("/v1/students/999/disciplines/123").
			Reply(200).
			JSON(expectedResult)

		client := Client{
			Host: host,
		}

		actualResult, err := client.GetStudentDiscipline(studentId, disciplineId)
		assert.Equal(t, expectedResult, actualResult)
		assert.NoError(t, err)
		assert.False(t, gock.HasUnmatchedRequest())
		assert.True(t, gock.IsDone())
	})

	t.Run("error api", func(t *testing.T) {
		gock.New(host).
			Get("/v1/students/999/disciplines/123").
			Times(3).
			Reply(500).
			JSON(`{
				"error": "Test error description"
			}`)

		client := Client{
			Host: host,
		}

		actualResult, err := client.GetStudentDiscipline(studentId, disciplineId)

		assert.Error(t, err)
		assert.Equal(t, "API error: Test error description", err.Error())
		assert.Empty(t, actualResult)
		assert.True(t, gock.IsDone())
	})

	t.Run("error http", func(t *testing.T) {
		gock.New(host).
			Get("/v1/students/999/disciplines/123").
			Times(3).
			Reply(500)

		client := Client{
			Host: host,
		}

		actualResult, err := client.GetStudentDiscipline(studentId, disciplineId)

		assert.Error(t, err)
		assert.Equal(t, "Receive http code: 500", err.Error())
		assert.Empty(t, actualResult)
		assert.True(t, gock.IsDone())
	})
}

func TestClient_GetStudentScore(t *testing.T) {
	fastRetries(t)
	t.Run("success", func(t *testing.T) {
		expectedResult := scoreapi.DisciplineScore{
			Discipline: scoreapi.Discipline{
				Id:   disciplineId,
				Name: "Капітал!",
			},
			Score: scoreapi.Score{
				Lesson: scoreapi.Lesson{
					Id:   lessonId,
					Date: time.Date(2023, time.Month(2), 12, 0, 0, 0, 0, time.Local),
					Type: scoreapi.LessonType{
						Id:        5,
						ShortName: "МК",
						LongName:  "Модульний контроль.",
					},
				},
				FirstScore:  floatPointer(4.5),
				SecondScore: nil,
				IsAbsent:    true,
			},
		}

		gock.New(host).
			Get("/v1/students/999/disciplines/123/scores/245").
			Reply(200).
			JSON(expectedResult)

		client := Client{
			Host: host,
		}

		actualResult, err := client.GetStudentScore(studentId, disciplineId, lessonId)
		assert.Equal(t, expectedResult, actualResult)
		assert.NoError(t, err)
		assert.False(t, gock.HasUnmatchedRequest())
		assert.True(t, gock.IsDone())
	})

	t.Run("error api", func(t *testing.T) {
		gock.New(host).
			Get("/v1/students/999/disciplines/123/scores/245").
			Times(3).
			Reply(500).
			JSON(`{
				"error": "Test error description"
			}`)

		client := Client{
			Host: host,
		}

		actualResult, err := client.GetStudentScore(studentId, disciplineId, lessonId)

		assert.Error(t, err)
		assert.Equal(t, "API error: Test error description", err.Error())
		assert.Empty(t, actualResult)
		assert.True(t, gock.IsDone())
	})

	t.Run("error http", func(t *testing.T) {
		gock.New(host).
			Get("/v1/students/999/disciplines/123/scores/245").
			Times(3).
			Reply(500)

		client := Client{
			Host: host,
		}

		actualResult, err := client.GetStudentScore(studentId, disciplineId, lessonId)

		assert.Error(t, err)
		assert.Equal(t, "Receive http code: 500", err.Error())
		assert.Empty(t, actualResult)
		assert.True(t, gock.IsDone())
	})
}

func floatPointer(value float32) *float32 {
	return &value
}

// fastRetries makes the retries of the test wait a millisecond, then two.
func fastRetries(t *testing.T) {
	previous := retryDelay
	retryDelay = time.Millisecond
	t.Cleanup(func() { retryDelay = previous })
}

// timeoutError is the error of a request that score-storage did not answer in time.
type timeoutError struct{}

func (timeoutError) Error() string   { return "timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestClient_retries(t *testing.T) {
	fastRetries(t)
	client := Client{Host: host}
	expectedResult := scoreapi.DisciplineScore{Discipline: scoreapi.Discipline{Id: disciplineId, Name: "Капітал!"}}

	t.Run("a 5xx of a restart, then a success", func(t *testing.T) {
		defer gock.Off()
		gock.New(host).Get("/v1/students/999/disciplines/123/scores/245").Reply(502)
		gock.New(host).Get("/v1/students/999/disciplines/123/scores/245").Reply(503)
		gock.New(host).Get("/v1/students/999/disciplines/123/scores/245").Reply(200).JSON(expectedResult)

		start := time.Now()
		actualResult, err := client.GetStudentScore(studentId, disciplineId, lessonId)

		assert.NoError(t, err)
		assert.Equal(t, expectedResult, actualResult)
		assert.GreaterOrEqual(t, time.Since(start), 3*time.Millisecond)
		assert.True(t, gock.IsDone())
	})

	t.Run("a network error, every time", func(t *testing.T) {
		defer gock.Off()
		gock.New(host).Get("/v1/students/999/disciplines/123/scores/245").Times(3).
			ReplyError(errors.New("connection refused"))

		_, err := client.GetStudentScore(studentId, disciplineId, lessonId)

		assert.ErrorContains(t, err, "connection refused")
		assert.False(t, IsClientError(err))
		assert.True(t, gock.IsDone())
	})

	t.Run("no retry of a timeout", func(t *testing.T) {
		defer gock.Off()
		gock.New(host).Get("/v1/students/999/disciplines/123/scores/245").ReplyError(timeoutError{})

		_, err := client.GetStudentScore(studentId, disciplineId, lessonId)

		assert.ErrorContains(t, err, "timeout")
		assert.True(t, gock.IsDone())
	})

	t.Run("no retry of a 4xx", func(t *testing.T) {
		defer gock.Off()
		gock.New(host).Get("/v1/students/999/disciplines/123/scores/245").
			Reply(404).
			JSON(scoreapi.ErrorResponse{Error: "Lesson not exists: 245"})

		_, err := client.GetStudentScore(studentId, disciplineId, lessonId)

		assert.EqualError(t, err, "API error: Lesson not exists: 245")
		assert.True(t, IsClientError(err))
		var statusErr *StatusError
		assert.ErrorAs(t, err, &statusErr)
		assert.Equal(t, 404, statusErr.StatusCode)
		assert.True(t, gock.IsDone())
	})

	t.Run("no retry of a wrong host", func(t *testing.T) {
		_, err := (&Client{Host: "http://wrong host"}).GetStudentScore(studentId, disciplineId, lessonId)

		assert.ErrorContains(t, err, "invalid character")
	})
}

func TestIsClientError(t *testing.T) {
	assert.True(t, IsClientError(&StatusError{StatusCode: 400}))
	assert.True(t, IsClientError(fmt.Errorf("wrapped: %w", &StatusError{StatusCode: 499})))
	assert.False(t, IsClientError(&StatusError{StatusCode: 500}))
	assert.False(t, IsClientError(&StatusError{StatusCode: 302}))
	assert.False(t, IsClientError(errors.New("connection refused")))
}

func TestHttpClient(t *testing.T) {
	assert.Equal(t, 5*time.Second, httpClient.Timeout)
}
