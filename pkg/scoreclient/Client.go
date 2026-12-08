package scoreclient

import (
	"errors"
	"fmt"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/scoreapi"
	"net"
	"net/http"
	"strconv"
	"time"
)

const Version = "/v1"

type ClientInterface interface {
	GetStudentDisciplines(studentId uint32) (response scoreapi.DisciplineScoreResults, err error)
	GetStudentDiscipline(studentId uint32, disciplineId int) (response scoreapi.DisciplineScoreResult, err error)
	GetStudentScore(studentId uint32, disciplineId int, lessonId int) (response scoreapi.DisciplineScore, err error)
}

type Client struct {
	Host string
}

// Timeout bounds a request to score-storage, the read of its response included.
const Timeout = 5 * time.Second

// httpClient makes the requests of all clients: http.DefaultClient has no timeout.
var httpClient = &http.Client{Timeout: Timeout}

// attempts is the number of times a request is made at most.
var attempts = 3

// retryDelay is the wait before the second attempt of a request.
var retryDelay = 200 * time.Millisecond

// StatusError is the error of a response whose status is not 200.
type StatusError struct {
	StatusCode int
	// Message is the error that the body of the response gives, if any.
	Message string
}

func (err *StatusError) Error() string {
	if err.Message != "" {
		return "API error: " + err.Message
	}
	return "Receive http code: " + strconv.Itoa(err.StatusCode)
}

// IsClientError tells whether err is the answer of score-storage to a wrong request, a 4xx status such as the
// 404 of a discipline or a lesson that it does not hold: the same request gets the same answer.
func IsClientError(err error) bool {
	var statusErr *StatusError
	return errors.As(err, &statusErr) && statusErr.StatusCode >= 400 && statusErr.StatusCode < 500
}

func (client *Client) GetStudentDisciplines(studentId uint32) (response scoreapi.DisciplineScoreResults, err error) {
	err = client.doRequest(fmt.Sprintf("/students/%d/disciplines", studentId), &response)
	return
}

func (client *Client) GetStudentDiscipline(studentId uint32, disciplineId int) (response scoreapi.DisciplineScoreResult, err error) {
	err = client.doRequest(fmt.Sprintf("/students/%d/disciplines/%d", studentId, disciplineId), &response)
	return
}

func (client *Client) GetStudentScore(studentId uint32, disciplineId int, lessonId int) (response scoreapi.DisciplineScore, err error) {
	err = client.doRequest(
		fmt.Sprintf("/students/%d/disciplines/%d/scores/%d", studentId, disciplineId, lessonId),
		&response,
	)
	return
}

// doRequest gets requestUri and decodes the response into responseInterface. It tries again after a network
// error or a 5xx status, such as the 502 or 503 of a restart of score-storage: attempts times at most, waiting
// retryDelay, then twice as long before each next attempt.
func (client *Client) doRequest(requestUri string, responseInterface any) error {
	delay := retryDelay
	for attempt := 1; ; attempt++ {
		retry, err := client.request(requestUri, responseInterface)
		if !retry || attempt >= attempts {
			return err
		}
		time.Sleep(delay)
		delay *= 2
	}
}

// request makes one request, and tells whether its failure is worth another attempt.
func (client *Client) request(requestUri string, responseInterface any) (retry bool, err error) {
	request, err := http.NewRequest(http.MethodGet, client.Host+Version+requestUri, nil)
	if err != nil {
		return false, err
	}

	response, err := httpClient.Do(request)
	if err != nil {
		// a score-storage that does not answer in time is not asked again: the user of telegram-app waits
		var netErr net.Error
		return !errors.As(err, &netErr) || !netErr.Timeout(), err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		statusErr := &StatusError{StatusCode: response.StatusCode}
		errorResponse := scoreapi.ErrorResponse{}
		if unmarshalResponse(response, &errorResponse) == nil {
			statusErr.Message = errorResponse.Error
		}
		return response.StatusCode >= http.StatusInternalServerError, statusErr
	}

	return false, unmarshalResponse(response, &responseInterface)
}
