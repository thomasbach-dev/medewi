// Package apijson holds the replies of medewid's JSON API, as medewid
// writes them and medewictl reads them: one definition for both sides,
// so a field cannot drift. It imports nothing that needs the database:
// dates are "2006-01-02" strings, states are their names.
//
// Request bodies are not here: medewid reads them with pointers, to tell
// a field left out from a zero, and each handler has its own.
package apijson

import (
	"encoding/json"
	"time"

	"github.com/thomasbach-dev/medewi/backup"
)

// Status is GET /api/status.
type Status struct {
	Connected     bool         `json:"connected"`
	SpecOK        bool         `json:"spec_ok"`
	Ready         bool         `json:"ready"`
	MachineReady  bool         `json:"machine_ready"`
	BrewOpen      bool         `json:"brew_open"`
	Power         string       `json:"power"`
	Firmware      string       `json:"firmware"`
	Temp          *float64     `json:"temp"`
	Setpoint      *float64     `json:"setpoint"`
	LastBrew      *Brew        `json:"last_brew"`
	Display       *Display     `json:"display"`
	ReleasedUntil *time.Time   `json:"released_until"`
	Apply         *ApplyStatus `json:"apply"`
	ReadStale     bool         `json:"machine_read_stale"`
	StaleLabel    string       `json:"stale_label"`
}

// Display is the machine's LCD as last mirrored.
type Display struct {
	Rows [4]string `json:"rows"`
	At   time.Time `json:"at"`
}

// ApplyStatus is the current or last apply, in short.
type ApplyStatus struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Message string `json:"message"`
}

// Point is one sample of a brew's curve.
type Point struct {
	TMs      int64    `json:"t_ms"`
	Temp     *float64 `json:"temp"`
	Setpoint *float64 `json:"setpoint"`
	Pressure *float64 `json:"pressure"`
	Flow     *float64 `json:"flow"`
	Heat     *float64 `json:"heat"`
	// Null for points stored before medewid kept them.
	PressureSetpoint *float64 `json:"pressure_setpoint"` // bar
	Volume           *float64 `json:"volume"`            // ml; null above 999 ml
	Ticks            *int64   `json:"ticks"`             // flow-meter tick counter
}

// Brew is one shot or flush.
type Brew struct {
	ID         int64       `json:"id"`
	StartedAt  time.Time   `json:"started_at"`
	EndedAt    *time.Time  `json:"ended_at"`
	Kind       string      `json:"kind"`
	DurationS  float64     `json:"duration_s"`
	PeakBar    float64     `json:"peak_bar"`
	VolumeML   *float64    `json:"volume_ml"` // null while open or when unknown
	Notes      string      `json:"notes"`
	Link       string      `json:"link"`
	Recipe     *BrewRecipe `json:"recipe"`
	Reported   Reported    `json:"reported"`
	GramsInG   *float64    `json:"grams_in_g"`
	GramsOutG  *float64    `json:"grams_out_g"`
	Deviation  *Deviation  `json:"deviation"`  // null when unlinked
	Suggestion *Suggestion `json:"suggestion"` // null without one
}

// BrewRecipe is the recipe version a brew is linked to.
type BrewRecipe struct {
	RecipeID   int64  `json:"recipe_id"`
	VersionID  int64  `json:"version_id"`
	VersionSeq int    `json:"version_seq"`
	CoffeeName string `json:"coffee_name"`
	DrinkName  string `json:"drink_name"`
	// BatchGramsInG is the grams in of the recipe's batch; null without.
	BatchGramsInG *float64 `json:"batch_grams_in_g"`
}

// Reported is what the machine reported during a brew.
type Reported struct {
	Label       string   `json:"label"`
	SetpointC   *float64 `json:"setpoint_c"`
	ProfileID   *int64   `json:"profile_id"`
	ProfileName string   `json:"profile_name"` // "" without a profile id
}

// Deviation compares a linked brew with its recipe version.
type Deviation struct {
	Profile     string `json:"profile"`
	Temperature string `json:"temperature"`
	Says        Says   `json:"says"`
}

// Says is what the recipe version asks for.
type Says struct {
	ProfileID    *int64   `json:"profile_id"` // null for a version from before profiles
	ProfileName  string   `json:"profile_name"`
	ProfileLabel string   `json:"profile_label"`
	TemperatureC float64  `json:"temperature_c"`
	Dose         string   `json:"dose"` // "" when not given
	DoseVolumeML *float64 `json:"dose_volume_ml"`
}

// Suggestion is the recipe a brew would link to.
type Suggestion struct {
	RecipeID   int64  `json:"recipe_id"`
	CoffeeName string `json:"coffee_name"`
	DrinkName  string `json:"drink_name"`
}

// Choice is the default and the next recipe.
type Choice struct {
	DefaultRecipeID *int64     `json:"default_recipe_id"`
	NextRecipeID    *int64     `json:"next_recipe_id"`
	NextUntil       *time.Time `json:"next_until"` // null without a next
}

// Roaster is an inventory roaster.
type Roaster struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Website  string `json:"website"`
	Notes    string `json:"notes"`
}

// Coffee is an inventory coffee; dates are "2006-01-02".
type Coffee struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	RoasterID     *int64  `json:"roaster_id"`
	RoasterName   string  `json:"roaster_name"`
	RoastedOn     *string `json:"roasted_on"`
	FirstFrozenOn *string `json:"first_frozen_on"`
	AgeAtFreezing *int    `json:"age_at_freezing_days"`
	Notes         string  `json:"notes"`
}

// Drink is an inventory drink.
type Drink struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Batch is one portioning of a coffee; dates are "2006-01-02".
type Batch struct {
	ID          int64      `json:"id"`
	CoffeeID    int64      `json:"coffee_id"`
	CoffeeName  string     `json:"coffee_name"`
	OpenedOn    string     `json:"opened_on"`
	GramsIn     *float64   `json:"grams_in"`
	Basket      string     `json:"basket"`
	DosesFrozen *int       `json:"doses_frozen"`
	FrozenOn    *string    `json:"frozen_on"`
	PortionedAt *time.Time `json:"portioned_at"`
	Correction  int        `json:"correction"`
	FinishedAt  *time.Time `json:"finished_at"`
	DosesLeft   *int       `json:"doses_left"`
}

// Version is one version of a recipe.
type Version struct {
	ID           int64     `json:"id"`
	Seq          int       `json:"seq"`
	CreatedAt    time.Time `json:"created_at"`
	TemperatureC float64   `json:"temperature_c"`
	Grind        string    `json:"grind"`
	TargetOutG   float64   `json:"target_out_g"`
	Dose         string    `json:"dose"`
	DoseVolumeML *float64  `json:"dose_volume_ml"`
	Note         string    `json:"note"`
	ProfileID    *int64    `json:"profile_id"`
	ProfileName  string    `json:"profile_name"`
	ProfileLabel string    `json:"profile_label"`
}

// Recipe is a recipe with its current version.
type Recipe struct {
	ID            int64      `json:"id"`
	BatchID       int64      `json:"batch_id"`
	DrinkID       int64      `json:"drink_id"`
	CoffeeName    string     `json:"coffee_name"`
	DrinkName     string     `json:"drink_name"`
	GramsIn       *float64   `json:"grams_in"`
	DosesLeft     *int       `json:"doses_left"`
	BatchFinished bool       `json:"batch_finished"`
	CreatedAt     time.Time  `json:"created_at"`
	Ratio         *float64   `json:"ratio"`
	Current       Version    `json:"current"`
	Default       bool       `json:"default"`
	Next          bool       `json:"next"`
	NextUntil     *time.Time `json:"next_until"` // null unless next
	// Description is the barista's line on the drink; "" when not given.
	Description string `json:"description"`
}

// RecipeDetail is a recipe with all its versions, oldest first.
type RecipeDetail struct {
	Recipe
	Versions []Version `json:"versions"`
}

// Profile is a profile of the library.
type Profile struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	Label      string          `json:"label"`
	Origin     string          `json:"origin"`
	CreatedAt  time.Time       `json:"created_at"`
	ArchivedAt *time.Time      `json:"archived_at"`
	MadeFromID *int64          `json:"made_from_id"`
	Fields     json.RawMessage `json:"fields"` // a backup.Profile
}

// Lineage is one profile of a "made from" chain.
type Lineage struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

// ProfileDetail is a profile with its lineage and the slots that hold it.
type ProfileDetail struct {
	Profile
	Lineage []Lineage `json:"lineage"`
	InSlots []int     `json:"in_slots"`
}

// ProfileImport is the answer to POST /api/profiles: the profile, and
// whether the import stored it (false: the library held its fields).
type ProfileImport struct {
	ProfileDetail
	Created bool `json:"created"`
}

// ReadSlot is one profile slot of a machine read.
type ReadSlot struct {
	Slot        int    `json:"slot"`
	Label       string `json:"label"`
	ProfileID   *int64 `json:"profile_id"`
	ProfileName string `json:"profile_name"` // "" for an empty slot
	Archived    bool   `json:"profile_archived"`
}

// MachineRead is one read of the machine's profiles and doses.
type MachineRead struct {
	ID         int64         `json:"id"`
	ReadAt     time.Time     `json:"read_at"`
	LastSeenAt time.Time     `json:"last_seen_at"`
	Origin     string        `json:"origin"`
	Firmware   string        `json:"firmware"`
	InUse      int           `json:"in_use"`
	SetpointC  *float64      `json:"setpoint_c"`
	Slots      []ReadSlot    `json:"slots"`
	Shared     backup.Shared `json:"shared"`
	Doses      []backup.Dose `json:"doses"`
}

// Refusal is the last read the daemon refused.
type Refusal struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

// MachineShow is GET /api/machine: the last read and whether the machine
// has moved on.
type MachineShow struct {
	Read        MachineRead `json:"read"`
	Stale       bool        `json:"stale"`
	StaleLabel  string      `json:"stale_label"`
	LastRefusal *Refusal    `json:"last_refusal"`
}

// Apply is an apply: its plan, its steps and its outcome.
type Apply struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Action   string   `json:"action"`
	Firmware string   `json:"firmware"`
	Changes  []Change `json:"changes"`
	// AllowOutOfRange: the plan was made with the override; a change
	// may lie outside its range (Change.OutOfRange).
	AllowOutOfRange bool       `json:"allow_out_of_range"`
	Power           string     `json:"power"`
	Blind           bool       `json:"blind"`
	Expires         *time.Time `json:"expires"` // null unless planned
	Steps           []Step     `json:"steps"`
	Result          string     `json:"result"`
	Message         string     `json:"message"`
	Findings        []string   `json:"findings"`
	Advice          string     `json:"advice"`
	// FirstOpen is the first reason the apply was open; a retry or
	// rollback keeps it. "" while it never was open.
	FirstOpen string `json:"first_open"`
}

// Change is one setting an apply changes.
type Change struct {
	Path string `json:"path"`
	Old  string `json:"old"`
	New  string `json:"new"`
	// OldMenu and NewMenu are old and new as the menu shows them, from
	// the image's bytes: "-", a word with its number ("SUSTAIN (1)"), on
	// or off, a time with tenths ("00m:02.5s"). For people; "" where the
	// layout knows no such form (old is a word it does not know), and in
	// an apply stored before these fields.
	OldMenu    string `json:"old_menu"`
	NewMenu    string `json:"new_menu"`
	AlreadySet bool   `json:"already_set"`
	// Word: the machine shows the setting as a word (old); new is the
	// number stored.
	Word bool `json:"word"`
	// OutOfRange: new lies outside the range the menu offers; this is
	// the range with its source, "" when inside or unknown.
	OutOfRange string `json:"out_of_range"`
}

// Step is one step of an apply, as it happened.
type Step struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Maintenance is one entry of the maintenance log. Kind is one of the keys
// of package maintenance.
type Maintenance struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	DoneAt    time.Time `json:"done_at"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
}

// MaintenanceLast is the newest entry of one kind; Last is null when none
// was made.
type MaintenanceLast struct {
	Kind string       `json:"kind"`
	Last *Maintenance `json:"last"`
}

// Settings are the machine's settings an apply can set, in the menu's
// order: GET /api/settings. medewictl settings show prints them as the one
// JSON object apply --json takes.
type Settings struct {
	Settings []Setting `json:"settings"`
	Notes    []string  `json:"notes"` // entries left out, "PATH: why"
}

// Setting is one setting: its path and its value as apply takes it.
type Setting struct {
	Path  string `json:"path"`
	Value string `json:"value"`
}

// Overview is GET /api/overview: what status prints.
type Overview struct {
	Counts        Counts          `json:"counts"`
	DefaultRecipe *OverviewRecipe `json:"default_recipe"` // nil: none set
	LastShot      *time.Time      `json:"last_shot"`      // start of the newest shot; nil without
	Attention     int             `json:"attention"`      // len(Check.Problems)
}

// Counts are the overview's numbers.
type Counts struct {
	Shots       int `json:"shots"`
	Coffees     int `json:"coffees"`
	OpenBatches int `json:"open_batches"`
}

// OverviewRecipe is the default recipe, named.
type OverviewRecipe struct {
	ID         int64  `json:"id"`
	CoffeeName string `json:"coffee_name"`
	DrinkName  string `json:"drink_name"`
}

// Problem is one thing GET /api/check finds not in order. The fields set
// depend on Kind: coffee-no-batch, batch-no-doses, batch-unportioned,
// batch-no-recipe, shots-unlinked, spec-not-ok, apply-open, read-stale.
type Problem struct {
	Kind       string  `json:"kind"`
	CoffeeID   *int64  `json:"coffee_id,omitempty"`
	CoffeeName string  `json:"coffee_name,omitempty"`
	BatchID    *int64  `json:"batch_id,omitempty"`
	RecipeID   *int64  `json:"recipe_id,omitempty"` // the batch's only recipe, if exactly one
	ShotIDs    []int64 `json:"shot_ids,omitempty"`  // newest first, at most 5
	MoreShots  int     `json:"more_shots,omitempty"`
	Reason     string  `json:"reason"`
}

// Check is GET /api/check: what is not in order, with shots since Since.
type Check struct {
	Since    time.Time `json:"since"`
	Problems []Problem `json:"problems"` // never null
}
