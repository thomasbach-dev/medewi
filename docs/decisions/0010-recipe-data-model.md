# 0010 — The recipe data model

Date: 2026-12-07. Status: accepted.

## Context

[Decision 0007](0007-settings-write-mechanisms.md) left the data model
open. Today every setting around a coffee lives in the barista's head:
grams in, grind setting, profile, temperature, target out. A shot in
the brew database cannot say which coffee it was or what it was meant
to be.

The design is in
[the recipe data model spec](../superpowers/specs/2026-12-06-recipe-data-model-design.md).
This record states what was decided; the spec has the reasons and the
detail.

## Decision

1. **A recipe belongs to one batch and one drink.** A batch is one
   portioning of a coffee: its grams in, its basket, its frozen doses.
   There is at most one recipe per batch and drink. A new batch starts
   without recipes; nothing is copied from an older batch of the same
   coffee.
2. **A recipe is a list of versions.** A version holds the temperature,
   the grind setting, the target out, the machine dose and its volume,
   and a note. A version is never changed or deleted (the store
   refuses both). A change after tasting adds a version. A shot will
   point at a version. The ratio is not stored: it is target out
   divided by the batch's grams in.
3. **A profile is fixed once stored.** An edit on the machine gives a
   new profile. It is kept as decoded fields only, not as the slot's
   bytes. The library holds more profiles than the machine has slots.
4. **medewi's recipe is the truth.** The machine holds a loaded copy
   at most. medewi records what the machine reported next to what the
   recipe says, and shows where they differ. In this phase medewi
   records only; it does not load a recipe onto the machine.
5. **The roaster is its own record.** The first freeze date belongs to
   the coffee. The day of weighing and freezing belongs to the batch.
6. **The database starts again at version 1, without a migration.**
   medewid does not delete the old file. It refuses it and says to
   move it away.

## Consequences

- The work comes in five slices, each with its own plan, branch and
  PR:
  1. Store and inventory: the new schema, roasters, coffees, drinks,
     batches, recipes and versions, the API and `medewictl`. The
     profile on a version is optional until slice 2.
  2. Profiles and machine reads: a typed profile decode, the library,
     the machine read and its history.
  3. Linking: a shot is linked to the default or next recipe; the
     deviation and the suggestion; grams in and out; doses left.
  4. Export of recipes, history and shots for an agent.
  5. Panel, after a round of mockups.
- A mapping session at the machine comes before slice 2. It assigns
  the 21 profile bytes and the menu entries that are not mapped yet,
  so that a profile decodes completely.
- Whether the machine was at temperature when a shot started is not
  derived. The brew records the setpoint and the temperature curve.
  A rule needs more captures; it is
  [issue #114](https://github.com/thomasbach-dev/medewi/issues/114).
- Loading a recipe onto the machine waits for a rule for the four
  slots. The tables are ready for it.
- An old database stops medewid at start (see
  [deployment.md](../deployment.md)). The old brews are not carried
  over.
