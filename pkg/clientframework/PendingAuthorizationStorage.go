package clientframework

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/redis/go-redis/v9"
)

// PendingAuthorizationExpiration is how long a login waits for its confirmation: the page of the authorizer
// sends the user on to the bot right after the login, so the user confirms it within seconds or minutes.
const PendingAuthorizationExpiration = events.ConfirmationCodeLifetime

const pendingAuthorizationPrefix = "pa:"

type PendingAuthorizationStorageInterface interface {
	Save(event *events.UserAuthorizedEvent) error
	Take(codeHash string) (*events.UserAuthorizedEvent, error)
}

// PendingAuthorizationStorage keeps the logins that wait for their confirmation, by the hash of their
// confirmation code.
type PendingAuthorizationStorage struct {
	redis redis.UniversalClient
}

func (storage *PendingAuthorizationStorage) Save(event *events.UserAuthorizedEvent) error {
	payload, _ := json.Marshal(event)
	return storage.redis.Set(
		context.Background(), pendingAuthorizationPrefix+event.ConfirmationCodeHash, payload,
		PendingAuthorizationExpiration,
	).Err()
}

// Take returns the login of the code hash, or nil if none waits for it, and removes it: a code confirms
// at most once.
func (storage *PendingAuthorizationStorage) Take(codeHash string) (*events.UserAuthorizedEvent, error) {
	payload, err := storage.redis.GetDel(context.Background(), pendingAuthorizationPrefix+codeHash).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}

	event := &events.UserAuthorizedEvent{}
	if err == nil {
		err = json.Unmarshal(payload, event)
	}
	if err != nil {
		return nil, err
	}

	return event, nil
}
