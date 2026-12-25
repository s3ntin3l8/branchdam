// Package settings resolves UI-configurable overrides on top of the
// config.yaml/.env base config that internal/config loads at startup.
//
// The precedence rule is: a row in app_settings existing IS the override,
// regardless of its value -- an operator explicitly setting a field to ""
// in the UI must beat a populated environment variable (e.g. disabling
// Immich). This is why Registry.Set functions always overwrite when an
// override is present, with no "is it non-empty" branch anywhere in this
// package. See Resolve's doc comment for the full contract.

package settings

import "github.com/s3ntin3l8/branchdam/internal/config"

// Kind is the wire/storage type of a Field's value.
type Kind int

const (
	KindString Kind = iota
	KindInt
	KindBool
	KindStringList
	KindPathRewriteList
	KindCameraClockOffsetList
	KindCameraTimezoneList
	KindCameraNameList
)

func (k Kind) String() string {
	switch k {
	case KindString:
		return "string"
	case KindInt:
		return "int"
	case KindBool:
		return "bool"
	case KindStringList:
		return "stringList"
	case KindPathRewriteList:
		return "pathRewriteList"
	case KindCameraClockOffsetList:
		return "cameraClockOffsetList"
	case KindCameraTimezoneList:
		return "cameraTimezoneList"
	case KindCameraNameList:
		return "cameraNameList"
	default:
		return "unknown"
	}
}

// ApplyMode describes when a Field's new value takes effect.
type ApplyMode int

const (
	// ApplyLive means a Store.Subscribe callback can act on the new value
	// immediately, with no process restart.
	ApplyLive ApplyMode = iota
	// ApplyRestart means the value is stored and reflected by Store.Effective,
	// but nothing in the running process re-reads it until next boot.
	ApplyRestart
	// ApplyNever means the field is never settable through this package at
	// all -- see Field.Editable.
	ApplyNever
)

func (a ApplyMode) String() string {
	switch a {
	case ApplyLive:
		return "live"
	case ApplyRestart:
		return "restart"
	case ApplyNever:
		return "never"
	default:
		return "unknown"
	}
}

// Field is one settable (or, for a non-editable field, merely
// display-only) point in config.Config. The registry is the single source
// of truth an HTTP DTO, a validation rule, and a UI form field are all
// generated from -- see docs/configuration.md's precedence section.
type Field struct {
	// Key identifies the field in app_settings and in the API, e.g.
	// "immich.apiUrl".
	Key   string
	Type  Kind
	Label string
	// Group names the section a UI would render this field under, e.g.
	// "Immich".
	Group  string
	Secret bool
	// Generatable marks a Secret field the UI may offer to fill with a
	// fresh cryptographically random value in place of requiring the
	// operator to paste one in. Only meaningful alongside Secret; ignored
	// otherwise.
	Generatable bool
	Apply       ApplyMode
	// Editable is false for fields this package refuses to ever write --
	// authz.groups (lockout risk), listenAddr/database.path (a running
	// process cannot change them). ReadOnlyReason explains why.
	Editable       bool
	ReadOnlyReason string

	// Get reads the field's current value out of cfg.
	Get func(cfg *config.Config) any
	// Set writes value into cfg. cfg is always a field-scoped shallow copy
	// (see Resolve) -- Set must assign, never mutate a slice/map in place,
	// or it would alias the original config.Config's storage.
	Set func(cfg *config.Config, value any) error
	// Validate checks a value before it is persisted or a stored override is loaded.
	// config.Load itself performs no validation at all (see
	// internal/config's doc comment). A nil Validate accepts any value of the right Kind.
	Validate func(value any) error
	// ValidateOnWriteOnly keeps existing overrides in effect when introducing
	// validation to an existing field whose values can still be applied.
	ValidateOnWriteOnly bool

	// EmptyMeansUnset opts this field into treating a literal, unexpanded
	// "${VAR}" base value the same as an empty one (see
	// IsUnresolvedEnvRef). This is correct for immich.apiUrl/libraryId,
	// where "not configured" and "" are the same state by design -- it
	// would be WRONG for most other fields: config.Load's whole "fails
	// loudly on a typo'd env var" contract (internal/config's doc comment)
	// depends on a literal ${VAR} staying visible downstream instead of
	// being silently emptied. Only set this on a field where "empty"
	// really is the field's own off-switch.
	EmptyMeansUnset bool

	Doc string
}

// Fields returns every registered field, in registration order.
func Fields() []Field {
	groups := [][]Field{immichFields, publishFields, serverFields, workersFields, thumbnailsFields, pruningFields, ingestFields, trashFields, metadataFields, mapFields, assetListFields, facesFields, smartSearchFields, graphFields, transcribeFields, llmFields, ocrFields, httpFields, agentFields, authzFields, pathRewriteFields}
	n := 0
	for _, g := range groups {
		n += len(g)
	}
	out := make([]Field, 0, n)
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// Lookup returns the field registered under key, or false if none is.
func Lookup(key string) (Field, bool) {
	for _, f := range Fields() {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
}
