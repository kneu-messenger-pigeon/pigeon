package kafkaconsumer

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
)

// ErrPermanent marks the error of a message that no retry can handle, such as a value that does not decode:
// the consumer logs and counts it, and commits the message. errors.Is tells such an error.
var ErrPermanent = errors.New("permanent error")

// Permanent marks err as permanent, with the text of err. It returns nil for nil.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

type permanentError struct {
	error
}

func (err permanentError) Unwrap() error {
	return err.error
}

func (err permanentError) Is(target error) bool {
	return target == ErrPermanent
}

// DecodeJSON decodes the JSON value of message into v. A value that does not decode never will:
// its error is permanent.
func DecodeJSON(message kafka.Message, v any) error {
	if err := json.Unmarshal(message.Value, v); err != nil {
		return Permanent(fmt.Errorf("decode %s: %w", events.GetEventName(message.Key), err))
	}
	return nil
}
