package events

import (
	"encoding/json"
	"github.com/stretchr/testify/assert"
	"testing"
)

func TestUserAuthorizedEvent_JSON(t *testing.T) {
	t.Run("check GenderToStringMap", func(t *testing.T) {
		var genderString string
		var ok bool

		genderString, ok = GenderToStringMap[UnknownGender]
		assert.True(t, ok)
		assert.Empty(t, genderString)

		genderString, ok = GenderToStringMap[Male]
		assert.True(t, ok)
		assert.NotEmpty(t, genderString)

		genderString, ok = GenderToStringMap[Female]
		assert.True(t, ok)
		assert.NotEmpty(t, genderString)

	})

	for genderId, genderString := range GenderToStringMap {
		t.Run("gender_"+genderString, func(t *testing.T) {
			event := UserAuthorizedEvent{
				Client:       "123",
				ClientUserId: "9239wqeeqw",
				StudentId:    929292,
				LastName:     "Іванов",
				FirstName:    "Петро",
				MiddleName:   "Петрович",
				Gender:       genderId,
			}

			jsonData, err := json.Marshal(event)
			assert.NoError(t, err)
			assert.NotEmpty(t, jsonData)

			encodedEvent := UserAuthorizedEvent{}

			err = json.Unmarshal(jsonData, &encodedEvent)
			assert.NoError(t, err)

			assert.Equal(t, event, encodedEvent)
		})
	}

}

func TestConfirmationCode(t *testing.T) {
	code := NewConfirmationCode()
	assert.True(t, IsConfirmationCode(code), code)
	assert.NotEqual(t, code, NewConfirmationCode())

	assert.False(t, IsConfirmationCode(""))
	assert.False(t, IsConfirmationCode("Запустити!"))
	assert.False(t, IsConfirmationCode(code[1:]))
	assert.False(t, IsConfirmationCode(code+"A"))
	assert.False(t, IsConfirmationCode("abcdefghijklmnopqrstuvwxyz"))

	// sha256 of "abc"
	assert.Equal(t, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", ConfirmationCodeHash("abc"))
}

func TestUserAuthorizedEvent_ConfirmationCodeHashJSON(t *testing.T) {
	withHash, _ := json.Marshal(UserAuthorizedEvent{ClientUserId: "1", StudentId: 2, ConfirmationCodeHash: "h"})
	assert.Contains(t, string(withHash), `"confirmation_code_hash":"h"`)

	// a logout has no confirmation code, and its JSON stays as it was
	logout, _ := json.Marshal(UserAuthorizedEvent{ClientUserId: "1"})
	assert.NotContains(t, string(logout), "confirmation_code_hash")
}
