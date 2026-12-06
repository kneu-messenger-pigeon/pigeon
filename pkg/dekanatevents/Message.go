package dekanatevents

import "encoding/json"

type Message struct {
	ReceiptHandle  *string `json:"-"`
	Timestamp      int64   `json:"timestamp"`
	Ip             string  `json:"ip"`
	Referer        string  `json:"referer"`
	FormHasChanges bool    `json:"formHasChanges"`
	Form           Form    `json:"form"`
	// FormPreviousValues holds, for each field the teacher changed, the value it had when the form opened.
	// The capture script sends it since it learned to; an older script, or a form it did not see open,
	// sends none, and then nothing is known about which fields changed. Any order of deploys works:
	// it is optional here, and an older consumer ignores it.
	FormPreviousValues PreviousValues `json:"formPreviousValues"`
}

// PreviousValues are the values that the changed fields of a form had when it opened (see Message).
// nil means the sender did not say which fields changed; an empty map means that none changed.
type PreviousValues Form

// UnmarshalJSON never fails: the values come from a browser, and a value it got wrong must not cost
// the whole event, which is still worth importing without them. Anything but an object of strings
// reads as nil, as if the sender had not sent the values.
func (values *PreviousValues) UnmarshalJSON(data []byte) error {
	var form Form
	if json.Unmarshal(data, &form) == nil {
		*values = PreviousValues(form)
	} else {
		*values = nil
	}
	return nil
}

func CreateMessage(jsonString *string, ReceiptHandle *string) (*Message, error) {
	eventMessage := Message{}
	err := json.Unmarshal([]byte(*jsonString), &eventMessage)
	eventMessage.ReceiptHandle = ReceiptHandle
	return &eventMessage, err
}

func (message *Message) ToEvent() (event interface{}, err error) {
	return message.Form.toEvent(message.Timestamp, message.ReceiptHandle, message.FormHasChanges, message.FormPreviousValues)
}

func (message *Message) ToJson() *string {
	jsonBytes, _ := json.Marshal(message)
	jsonString := string(jsonBytes)
	return &jsonString
}

func (message *Message) HasValidForm() (valid bool) {
	return message.Form.isValidEventForm()
}
