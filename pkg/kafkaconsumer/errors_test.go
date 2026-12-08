package kafkaconsumer

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
)

func TestPermanent(t *testing.T) {
	cause := errors.New("lesson not found")
	err := Permanent(cause)

	assert.ErrorIs(t, err, ErrPermanent)
	assert.ErrorIs(t, err, cause)
	assert.EqualError(t, err, "lesson not found")
	assert.NotErrorIs(t, cause, ErrPermanent)
	assert.Nil(t, Permanent(nil))
}

func TestDecodeJSON(t *testing.T) {
	type event struct {
		Year int
	}

	t.Run("decodes", func(t *testing.T) {
		var actual event
		err := DecodeJSON(kafka.Message{Key: []byte("Event"), Value: []byte(`{"Year":2026}`)}, &actual)

		assert.NoError(t, err)
		assert.Equal(t, event{Year: 2026}, actual)
	})

	t.Run("a value that does not decode is a permanent error", func(t *testing.T) {
		var actual event
		err := DecodeJSON(kafka.Message{Key: []byte("Event-1"), Value: []byte("not json")}, &actual)

		assert.ErrorIs(t, err, ErrPermanent)
		var syntaxError *json.SyntaxError
		assert.ErrorAs(t, err, &syntaxError)
		assert.EqualError(t, err, "decode Event: invalid character 'o' in literal null (expecting 'u')")
	})
}
