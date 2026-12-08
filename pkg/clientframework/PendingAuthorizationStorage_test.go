package clientframework

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
)

func TestPendingAuthorizationExpiration(t *testing.T) {
	// templates/LoginNotFound.md tells the user so
	assert.Equal(t, 30*time.Minute, PendingAuthorizationExpiration)
}

func TestPendingAuthorizationStorage(t *testing.T) {
	event := &events.UserAuthorizedEvent{
		Client:               testClientName,
		ClientUserId:         "chat-1",
		StudentId:            999,
		LastName:             "Потапенко",
		FirstName:            "Андрій",
		MiddleName:           "Петрович",
		Gender:               events.Male,
		ConfirmationCodeHash: "hash-1",
	}

	t.Run("save and take once", func(t *testing.T) {
		redisServer := miniredis.RunT(t)
		storage := &PendingAuthorizationStorage{redis: redis.NewClient(&redis.Options{Addr: redisServer.Addr()})}

		assert.NoError(t, storage.Save(event))
		assert.Equal(t, PendingAuthorizationExpiration, redisServer.TTL("pa:hash-1"))

		taken, err := storage.Take("hash-1")
		assert.NoError(t, err)
		assert.Equal(t, event, taken)

		taken, err = storage.Take("hash-1")
		assert.NoError(t, err)
		assert.Nil(t, taken)
	})

	t.Run("expired", func(t *testing.T) {
		redisServer := miniredis.RunT(t)
		storage := &PendingAuthorizationStorage{redis: redis.NewClient(&redis.Options{Addr: redisServer.Addr()})}

		assert.NoError(t, storage.Save(event))
		redisServer.FastForward(PendingAuthorizationExpiration + time.Second)

		taken, err := storage.Take("hash-1")
		assert.NoError(t, err)
		assert.Nil(t, taken)
	})

	t.Run("broken value", func(t *testing.T) {
		redisServer := miniredis.RunT(t)
		storage := &PendingAuthorizationStorage{redis: redis.NewClient(&redis.Options{Addr: redisServer.Addr()})}
		assert.NoError(t, redisServer.Set("pa:hash-1", "{"))

		taken, err := storage.Take("hash-1")
		assert.Error(t, err)
		assert.Nil(t, taken)
	})

	t.Run("redis error", func(t *testing.T) {
		redisServer := miniredis.RunT(t)
		storage := &PendingAuthorizationStorage{redis: redis.NewClient(&redis.Options{Addr: redisServer.Addr()})}
		redisServer.SetError("ERR test")

		assert.Error(t, storage.Save(event))
		taken, err := storage.Take("hash-1")
		assert.ErrorContains(t, err, "ERR test")
		assert.Nil(t, taken)
	})
}
