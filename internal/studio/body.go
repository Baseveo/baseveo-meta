package studio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/baseveo/baseveo-go/httperror"
)

// maxBodyBytes leaves room for a script of MaxContentBytes once escaped in JSON.
const maxBodyBytes = 2 << 20

var bodyDecoder = httperror.BodyDecoder{ErrorCode: "invalid_input", MaxBytes: maxBodyBytes}

// field is a member of a JSON body that tells absent, null and a value apart: null moves to the
// top, absent changes nothing.
type field[Value string | bool] struct {
	present bool
	// value is nil for null, and for a value of another type, which wrongType reports.
	value     *Value
	wrongType bool
}

// UnmarshalJSON implements json.Unmarshaler. It keeps a wrong type for the handler, since an
// error from here would lose the name of the field.
func (member *field[Value]) UnmarshalJSON(data []byte) error {
	*member = field[Value]{present: true}
	if bytes.Equal(data, []byte("null")) {
		return nil
	}
	var value Value
	if err := json.Unmarshal(data, &value); err != nil {
		member.wrongType = true
		return nil
	}
	member.value = &value
	return nil
}

type folderBody struct {
	Name     field[string] `json:"name"`
	ParentID field[string] `json:"parent_id"`
}

type scriptBody struct {
	Name     field[string] `json:"name"`
	FolderID field[string] `json:"folder_id"`
	Content  field[string] `json:"content"`
	Favorite field[bool]   `json:"favorite"`
}

// check returns the answer to a body that cannot be saved, or nil. A new folder needs its name.
func (body folderBody) check(isNew bool) *httperror.Response {
	if !isNew && !body.Name.present && !body.ParentID.present {
		return emptyUpdate("name", "parent_id")
	}
	if refusal := checkName(body.Name, isNew); refusal != nil {
		return refusal
	}
	return checkFolderID("parent_id", body.ParentID)
}

// check returns the answer to a body that cannot be saved, or nil. A new script needs its name.
func (body scriptBody) check(isNew bool) *httperror.Response {
	if !isNew && !body.Name.present && !body.FolderID.present && !body.Content.present && !body.Favorite.present {
		return emptyUpdate("name", "folder_id", "content", "favorite")
	}
	if refusal := checkName(body.Name, isNew); refusal != nil {
		return refusal
	}
	if refusal := checkFolderID("folder_id", body.FolderID); refusal != nil {
		return refusal
	}
	if body.Favorite.present && body.Favorite.value == nil {
		return wrongType("favorite", "true or false")
	}
	switch content := body.Content; {
	case !content.present:
		return nil
	case content.value == nil:
		return wrongType("content", "a string")
	case len(*content.value) > MaxContentBytes:
		return invalidInput("content_too_large", "content", "a script holds at most 1 MiB")
	default:
		return checkCharacters("content", *content.value)
	}
}

func checkName(name field[string], required bool) *httperror.Response {
	switch {
	case !name.present && !required:
		return nil
	case !name.present:
		return invalidInput("empty_name", "name", "a name is required")
	case name.value == nil:
		return wrongType("name", "a string")
	case strings.TrimSpace(*name.value) == "":
		return invalidInput("empty_name", "name", "the name is empty")
	case utf8.RuneCountInString(*name.value) > MaxNameLength:
		return invalidInput("name_too_long", "name", fmt.Sprintf("a name holds at most %d characters", MaxNameLength))
	default:
		return checkCharacters("name", *name.value)
	}
}

// checkFolderID accepts null, the top. An ID that is not a UUID names no folder.
func checkFolderID(parameter string, id field[string]) *httperror.Response {
	if id.wrongType {
		return wrongType(parameter, "a string or null")
	}
	return nil
}

// checkCharacters refuses the one character that Postgres text cannot hold.
func checkCharacters(parameter, value string) *httperror.Response {
	if strings.ContainsRune(value, 0) {
		return invalidInput("invalid_character", parameter, fmt.Sprintf("field %q must not hold the character U+0000", parameter))
	}
	return nil
}

func wrongType(parameter, expected string) *httperror.Response {
	return invalidInput("invalid_field_type", parameter, fmt.Sprintf("field %q must be %s", parameter, expected))
}

func emptyUpdate(fields ...string) *httperror.Response {
	refusal := invalidInput("empty_update", "body", "give at least one field to change")
	refusal.Expected = fields
	return refusal
}

func invalidInput(reason, parameter, message string) *httperror.Response {
	return &httperror.Response{Error: "invalid_input", Reason: reason, Message: message, Parameter: parameter}
}

// move returns where the body sends the folder or script, nil when it does not say.
func move(folderID field[string]) *Move {
	if !folderID.present {
		return nil
	}
	return &Move{FolderID: folderID.value}
}

// valueOr returns the member's value, or fallback without one.
func valueOr[Value string | bool](member field[Value], fallback Value) Value {
	if member.value == nil {
		return fallback
	}
	return *member.value
}
