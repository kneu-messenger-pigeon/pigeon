package events

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
)

const UserAuthorizedEventName = "UserAuthorizedEvent"

// UserAuthorizedEvent binds the client user (a chat) to a student, or unbinds it with StudentId 0 (a logout).
//
// A login made through the authorizer carries ConfirmationCodeHash: the client binds the student only
// when the user sends it the confirmation code from the same chat that asked for the login link. So a
// login link that someone passes to another student does not bind that student's scores to their chat.
type UserAuthorizedEvent struct {
	Client       string
	ClientUserId string
	StudentId    uint

	LastName   string `json:"last_name"`
	FirstName  string `json:"first_name"`
	MiddleName string `json:"middle_name"`
	Gender     Gender `json:"gender"`

	ConfirmationCodeHash string `json:"confirmation_code_hash,omitempty"`
}

// confirmationCodePattern is the format of NewConfirmationCode: 26 characters of base32, which a
// Telegram deep link (?start=<code>) can carry as is.
var confirmationCodePattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// NewConfirmationCode makes a confirmation code of a login: 128 random bits.
func NewConfirmationCode() string {
	return rand.Text()
}

// IsConfirmationCode tells whether the text has the format of a confirmation code.
func IsConfirmationCode(text string) bool {
	return confirmationCodePattern.MatchString(text)
}

// ConfirmationCodeHash is what UserAuthorizedEvent carries of a confirmation code, so that the code
// itself is only in the redirect to the client and in the message the user sends to it.
func ConfirmationCodeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

type Gender int8

const (
	UnknownGender Gender = iota
	Male
	Female
)

var GenderToStringMap = map[Gender]string{
	UnknownGender: "",
	Male:          "male",
	Female:        "female",
}

func (gender *Gender) String() string {
	return GenderToStringMap[*gender]
}

func GenderFromString(GenderInputString string) (gender Gender) {
	for GenderCandidate, GenderCandidateString := range GenderToStringMap {
		if GenderInputString == GenderCandidateString {
			gender = GenderCandidate
			break
		}
	}
	return
}

// MarshalJSON marshals the enum as a quoted json string
func (gender Gender) MarshalJSON() ([]byte, error) {
	return json.Marshal(gender.String())
}

// UnmarshalJSON unmashals a quoted json string to the enum value
func (gender *Gender) UnmarshalJSON(b []byte) error {
	var genderJsonString string
	err := json.Unmarshal(b, &genderJsonString)
	if err == nil {
		*gender = GenderFromString(genderJsonString)
	}

	return err
}
