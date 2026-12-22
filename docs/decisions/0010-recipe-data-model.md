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
   refuses both). A change after tasting adds a version. A shot points
   at a version. The ratio is not stored: it is target out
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

7. **Slice 2 settled the profile and the machine read** (the plan:
   [profiles and machine reads](../superpowers/plans/2026-12-07-profiles-machine-reads.md)).
   - A profile is kept as decoded fields only: the points, the
     pre-infusion and shot settings, the end mode, the track values, the
     cue and the two profile setpoints. No raw slot bytes, no image and
     no `MCu` text are stored.
   - Reserved bytes refuse a read. A slot's reserved bytes hold the same
     value in every slot of every backup; a read that finds another value
     is refused, with the slot, the offset, the value found and the value
     expected. Nothing is stored then. The bytes next to the machine-wide
     settings and in the dose records are not mapped and not checked.
     Pump-power points were never seen and refuse a read too.
   - Identity is the decoded fields without the label. The library holds
     one profile for them, found again when they return. It keeps the
     first label it was seen under; each read keeps the label per slot.
     A slot is empty when it has no point in either list and every other
     field is unset. The fields are stored as canonical JSON
     (`backup.Profile`); a change to that JSON needs a migration of
     `profiles.fields`, or every slot becomes a new profile.
   - An import from a file (`medewictl profile import`, #180) follows the
     same rules: its fields are checked against the slot's encoding and
     brought into the form a read gives (`backup.ParseProfile`), so a
     profile read from the machine and the same one imported are one
     profile. Fields the library holds find that profile, unchanged; a
     new one has origin `import`. Nothing goes to the machine; loading a
     profile into a slot is a write of its own (#180, part 2). An
     imported label must be printable ISO 8859-1, at most 9 characters;
     a read keeps any byte, so a label with a control character goes
     `show` → `import` only with `--label`.
   - A read is made on three occasions: on request
     (`medewictl machine read`), after an apply's read-back and when a
     client fetches the `MCm` backup. A read equal to the one before
     stores nothing new; only its "last seen" moves.
   - The profile settings of the whole machine (`Execute PI`,
     `Execute shot`, `Drop ends PI`, `Limit`, `Flood`) belong to a
     read, not to a profile. A read that differs only in them is a new
     read and makes no new profile. A dose is part of a read, not a
     library record.
   - A read is stale when the label of the selected profile in the
     report stream is the label of no slot of the last read. The mark
     lives in memory: after a restart the next report sets it again.
   - A refused read never fails what triggered it. A backup or an apply
     goes on; the refusal and its time are kept in memory and shown by
     `medewictl machine show`.
   - A stored profile is never changed in its fields or label and never
     deleted. Its library name, its "made from" and its archive mark
     can change. A recipe version names its profile.
   - The database moves from schema version 1 to 2 by itself at start
     (see [deployment.md](../deployment.md)).

8. **Slice 3 settled how a shot is linked** (the plan:
   [linking shots to recipes](../superpowers/plans/2026-12-07-recipe-linking.md)).
   - A shot is linked once, when it closes. A brew that looked like a
     shot is checked at that moment and marked as examined, linked or
     not. It is never examined twice: a shot that closed with nothing to
     link to stays unlinked, also when a default is set later. A brew
     that a crash closed is not linked; what it looked like is not known.
   - The rule: the next recipe if it was tapped at or before the pump
     started, no more than 30 minutes before, and its batch is open; else
     the default if its batch is open; else nothing. A next that was used
     is cleared. A tap during or after the shot does not count as the
     shot's next; it can still be a move. A tap after the pump started
     stays set and counts for the following shot, within its 30 minutes.
     Next holds for one shot or 30
     minutes, whichever comes first. Finishing a batch clears the default
     and the next when they belong to it.
   - The version linked is the one current at pump start, for the
     automatic link too. A later version does not change a shot.
   - What the machine reported (the selected profile's label, the
     setpoint and the profile) is written once, when the pump starts.
     The profile is resolved then, from the last machine read medewi
     holds: it is the one slot of that read that carries the label, and
     none when there is no read or no single slot fits. A later read
     does not change it.
   - The deviation is computed on reading, not stored: versions,
     profiles and the reported values never change. The profile differs
     by id, else by label. The temperature differs when it is more than
     0.5 °C apart from the version's. What cannot be compared is
     unknown, never a deviation. The suggestion is stored, because it
     depends on which recipes were open at the time: when a shot
     deviates and exactly one other open recipe fits both profile and
     temperature, that recipe is kept as the shot's suggestion. It
     moves nothing and can be dropped.
   - medewi never moves a shot by itself. Every later change is the
     barista's: a move to another recipe or to nothing (any brew but a
     flush, also a truncated one, also to a recipe of a finished
     batch), the grams in and out of the shot, dropping the suggestion.
   - Every linked shot counts a dose for the batch it is linked to, if
     it started at or after the batch was portioned, a moved one too.
     Doses left is the frozen doses, less those shots, plus the
     correction. It can go below zero.
   - A version whose temperature is more than 0.5 °C from its profile's
     own setpoint gets a warning when it is added; it is still stored.
   - The database moves from schema version 2 to 3 by itself at start
     (see [deployment.md](../deployment.md)). Brews from before have no
     reported values and no link, show no deviation and can be moved by
     hand.
   - A pump run found running at the start of a session is waited out
     and not recorded (2026-12-08). Before, a shot cut by a lost
     connection became two brews, both linked: two doses counted, and
     with a next set the halves could go to different recipes. Now the
     shot is at most one brew, its first part, with a truncated kind.
     The cost: that brew's duration and volume are too low; after a
     daemon restart mid-shot the first part is not linked (a crash or
     shutdown closed it) and the barista links it by hand; a shot
     running when medewid starts fresh leaves no brew and counts no
     dose. The metrics skip the rest of the run too, so they agree with
     the database.

9. **Slice 4 settled the export** (the plan:
   [the export](../superpowers/plans/2026-12-08-recipe-export.md)).
   - `medewictl export` (`GET /api/export`) gives one JSON document,
     marked `"format": "medewi-export/1"`. It is nested the way the
     model is: coffee, batch, recipe, version, and under each version
     the shots linked to it. Profiles are listed once at the end and
     referred to by id. Versions and shots come oldest first, so the
     journal reads from top to bottom.
   - The document explains itself: an `about` text, units in the field
     names, `null` for what is not known. A shot's grams in is its own
     value or else the batch's, and a field says which. A shot that a
     crash closed has no duration, peak or volume: they are `null`.
   - Without a filter everything is exported, finished batches too.
     One coffee, one batch or one recipe can be picked. A time range
     limits the shots; a recipe stays when it has a shot or a new
     version in the range, and then with all its versions.
   - Shots linked to no recipe are not in the document. It counts them
     (`shots_not_linked`), so that missing links are noticed. Only
     shots that were examined when they closed are counted, not brews
     from before schema version 3.
   - The curve comes only when asked for (`--curve`), as a list of
     column names and rows. It is not thinned out. Schema version 5
     added three columns at the end (`pressure_setpoint_bar`,
     `volume_ml`, `flow_meter_ticks`; null for older shots) under the
     same format mark: a reader that goes by the names or the
     positions keeps working.
   - The export reads only. An agent's result comes back as a new
     recipe version (`medewictl recipe set`).

10. **Slice 5 settled the panel** (the design:
    [the recipe panel](../superpowers/specs/2026-12-09-recipe-panel-design.md),
    the plan: [the recipe panel](../superpowers/plans/2026-12-09-recipe-panel.md)).
    - The panel has two views. Every phone gets the regular's view
      first; a cookie keeps the barista's. The state behind both (the
      default, the next recipe, the shots) is the daemon's, so two
      phones show the same.
    - The regular picks a drink and reads the steps: the coffee, the
      grinder setting, the button to press. The pick sets the next
      recipe. The profile is not on her screen; a warning appears when
      the machine has another profile selected than the recipe wants,
      by the comparison a shot's deviation uses.
    - "ready" on her top line is the machine's own READY, for now. It
      comes once after heating: after a restart of medewid with a hot
      machine the line says "heating" until the machine has slept once.
      The rule sits in one function, to be replaced by a better signal.
    - The barista's page shows the last shot (link, deviation,
      suggestion, grams in and out, note, a move), the open recipes
      (default, next), today's other brews and the machine controls.
    - The "adjust" form adds a version from the phone, with another
      grind setting or target out and a note. Everything else is copied
      from the current version. A save is refused when nothing changed
      and when another version was added since the form was opened.
    - The panel sets no temperature, until it is decided where the
      temperature lives
      ([#132](https://github.com/thomasbach-dev/medewi/issues/132)), and
      it sends the machine nothing new. Selecting the recipe's profile
      on the machine is
      [#133](https://github.com/thomasbach-dev/medewi/issues/133).
    - A recipe has a description: one line in the barista's words, at
      most 80 bytes, not part of a version. It stands on the regular's
      button, where the coffee's name helps her little. The database
      moves from schema version 3 to 4 by itself at start (see
      [deployment.md](../deployment.md)); the export carries the
      description under the same format mark.
    - medewid renders the panel with Go templates, and htmx swaps the
      parts of a page in place. The reason: what is coming (the
      inventory, tasting tags, maintenance, guidance) is forms, lists
      and state that lives in the daemon; the rules stay in Go with
      tests, and the project keeps one toolchain. Graphs will be
      scripts next to it. htmx is pinned at 4.0.2 by the flake and is
      not in the repository. The panel turns off its swapping of error
      answers (`noSwap` in `panel.js`), which htmx 4 does by default.
    - Still to come on the panel, each with its own design: tasting
      tags (the raw shot and the drink told apart), then the inventory.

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
  5. Panel, after a round of mockups (item 10).
- The mapping session at the machine came before slice 2 (done
  2026-12-07). The profile slot is fully mapped; the reserved bytes are
  in [machine-behaviour.md](../machine-behaviour.md).
- Whether the machine was at temperature when a shot started is not
  derived. The brew records the setpoint and the temperature curve.
  A rule needs more captures; it is
  [issue #114](https://github.com/thomasbach-dev/medewi/issues/114).
- Loading a recipe onto the machine waits for a rule for the four
  slots. The tables are ready for it.
- An old database stops medewid at start (see
  [deployment.md](../deployment.md)). The old brews are not carried
  over.
