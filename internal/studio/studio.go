// Package studio keeps what Studio saves in the project's own database: SQL scripts and the
// folders that hold them.
package studio

import (
	"context"
	"errors"
	"time"
)

// Limits of what is saved. The migrations hold the same lengths.
const (
	// MaxNameLength is in characters.
	MaxNameLength = 255
	// MaxContentBytes is the size of a script, in UTF-8.
	MaxContentBytes = 1 << 20
	// MaxScripts is per project.
	MaxScripts = 10_000
)

var (
	// ErrUnknownFolder reports a folder that does not exist.
	ErrUnknownFolder = errors.New("unknown folder")
	// ErrUnknownParent reports a folder to put something in that does not exist.
	ErrUnknownParent = errors.New("unknown parent folder")
	// ErrUnknownScript reports a script that does not exist.
	ErrUnknownScript = errors.New("unknown script")
	// ErrNameTaken reports a folder named like another one beside it.
	ErrNameTaken = errors.New("folder name taken")
	// ErrFolderNotEmpty reports a folder to delete that holds a folder or a script.
	ErrFolderNotEmpty = errors.New("folder not empty")
	// ErrFolderCycle reports a folder to move into itself or into a folder it holds.
	ErrFolderCycle = errors.New("folder moved into itself")
	// ErrTooManyScripts reports a project that already holds MaxScripts scripts.
	ErrTooManyScripts = errors.New("too many scripts")
)

// Folder holds scripts and other folders.
type Folder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// ParentID is nil for a folder at the top.
	ParentID  *string   `json:"parent_id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ScriptSummary is a script without its content, as lists give it.
type ScriptSummary struct {
	ID string `json:"id"`
	// FolderID is nil for a script outside any folder.
	FolderID *string `json:"folder_id"`
	Name     string  `json:"name"`
	Favorite bool    `json:"favorite"`
	// Kind is sql; logs is reserved for saved log queries.
	Kind string `json:"kind"`
	// CreatedBy is the account that saved it, nil in a self-hosted project.
	CreatedBy *string   `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Script is a saved SQL script.
type Script struct {
	ScriptSummary
	Content string `json:"content"`
}

// NewScript is a script to save.
type NewScript struct {
	Name     string
	FolderID *string
	Content  string
	Favorite bool
}

// Move says where a folder or a script goes; a nil *Move leaves it where it is.
type Move struct {
	// FolderID is nil for the top.
	FolderID *string
}

// FolderChange holds what changes in a folder; nil fields stay as they are.
type FolderChange struct {
	Name *string
	Move *Move
}

// ScriptChange holds what changes in a script; nil fields stay as they are.
type ScriptChange struct {
	Name     *string
	Move     *Move
	Content  *string
	Favorite *bool
}

// ScriptFilter keeps some of the scripts; nil fields keep all of them.
type ScriptFilter struct {
	FolderID *string
	Favorite *bool
}

// Store keeps folders and scripts. Every ID it takes is a UUID.
type Store interface {
	// Folders lists every folder by name; their ParentID gives the tree.
	Folders(ctx context.Context) ([]Folder, error)
	// CreateFolder fails with ErrUnknownParent or ErrNameTaken.
	CreateFolder(ctx context.Context, name string, parentID *string) (Folder, error)
	// UpdateFolder fails with ErrUnknownFolder, ErrUnknownParent, ErrNameTaken or
	// ErrFolderCycle.
	UpdateFolder(ctx context.Context, id string, change FolderChange) (Folder, error)
	// DeleteFolder fails with ErrUnknownFolder or ErrFolderNotEmpty.
	DeleteFolder(ctx context.Context, id string) error

	// Scripts lists by name the scripts that filter keeps.
	Scripts(ctx context.Context, filter ScriptFilter) ([]ScriptSummary, error)
	// Script fails with ErrUnknownScript.
	Script(ctx context.Context, id string) (Script, error)
	// CreateScript fails with ErrUnknownParent or ErrTooManyScripts.
	CreateScript(ctx context.Context, script NewScript) (Script, error)
	// UpdateScript fails with ErrUnknownScript or ErrUnknownParent.
	UpdateScript(ctx context.Context, id string, change ScriptChange) (Script, error)
	// DeleteScript fails with ErrUnknownScript.
	DeleteScript(ctx context.Context, id string) error
}
