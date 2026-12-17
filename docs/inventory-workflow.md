# Inventory workflow

From a new bag of coffee to a recipe with doses left. The commands are
`medewictl`'s; `medewictl GROUP --help` has every option. The data model
is in [decision 0010](decisions/0010-recipe-data-model.md), the use case
in [UC10](use-cases.md).

## 1. A new coffee

```sh
medewictl roaster add 'Example Roasters' --location Berlin   # only if it is a new roaster
medewictl coffee add 'House blend' --roaster 1 --roasted 2026-11-24
```

Both print the new record; the id is the first `#N`.

## 2. Opening a package

```sh
medewictl batch open 3          # 3 is the coffee's id; --opened DATE if it was earlier
```

The first `#N` it prints is the batch's id, not the coffee's.

A batch is one package you opened. It has no doses yet: you have not
portioned it.

## 3. Dialing in

Before you portion, find the recipe on the open batch. `recipe add --batch`
takes an open batch, portioned or not: dialing in is a recipe on the open batch.

```sh
medewictl recipe add --batch 2 --drink 1 --temp 93 --grind 14 --out 36 --profile 4
medewictl recipe default 5      # new shots now link to recipe 5
```

Pull trial shots. Weigh what you want to keep (`brew weigh`, below).
Change the recipe with `recipe set 5 --grind 13`: every change adds a
version, and every trial shot keeps the version it was pulled with, so
you can see which setting gave which shot. `recipe show 5` lists the
versions.

Trial shots before the portioning do not use up doses.

## 4. Portioning

When the beans are weighed into doses:

```sh
medewictl batch portion 2 --grams-in 18 --basket 'IMS 18' --doses 12 --frozen 2026-11-25
```

`--frozen` is optional. From now on every shot that started at or after
the portioning and is linked to a recipe of this batch uses up one dose;
`batch list` shows the doses left.

## 5. The first shots

```sh
medewictl brew list                          # the newest shots, with their recipe
medewictl brew weigh 415 --in 18 --out 36    # grams in and out of this shot
medewictl brew note 415 'a bit sour, grind finer'
```

## A shot ran before the batch or recipe existed

A shot is linked to a recipe once, when it ends: the default or the next
one. If it ran before, link it yourself:

```sh
medewictl brew move 415 --to 5        # or --none; --suggested only where brew show prints "fits:"
```

Only shots that started at or after the portioning use up doses. A shot
that started before it does not, however you link it. If the count is
off for another reason, correct it by hand:

```sh
medewictl batch correct 2 --by=-1     # add -1 to the correction; the sign may be either
```

## What `status` and `check` show

`medewictl status` is the first glance: medewid, the machine, the default
recipe, the counters and how many things need attention. That number is
the count of problems `medewictl check` lists.

`medewictl check` prints each problem with the commands that fix it,
and exits 1 if there are any. It counts shots of the last 14 days
(`--since T` for another window). It changes nothing.

| It says | What to do |
| --- | --- |
| a coffee with no batch | `batch open COFFEE_ID` if you opened a package; otherwise ignore it |
| a batch opened but not portioned (more than 14 days) | `batch portion ID --grams-in G --basket TEXT --doses N` |
| a batch with no recipe | `recipe add --batch ID ...` |
| a batch with no doses left | the shots from before the portioning have no recipe, and linking them does not change the doses (`brew move ID --to RECIPE` still files them, when the batch has one recipe); count off: `batch correct ID --by=N`; bag empty: `batch finish ID` |
| shots linked to no recipe | `brew move ID --to RECIPE` (`recipe list` shows the ids) |
| the machine does not answer to the spec | `machine status` |
| an apply is left open | `settings apply --status`, then retry, roll back or close (the [runbook](runbooks/eeprom-restore.md)) |
| the machine's profile changed since it was read | `machine read` |

## Flushes

A flush is water run through the group without a shot: the pump runs
and the machine reports it as a flush, not as a brew. `brew list` hides
flushes; `brew list --all` shows them. They stay in the database for
now; issue #181 asks whether they should.
