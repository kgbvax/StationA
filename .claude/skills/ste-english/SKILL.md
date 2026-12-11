---
name: ste-english
description: Write and check ASD-STE100 Simplified Technical English for the stationa PRD and other stationa docs; use when authoring or editing files under PRD/, or on request ("in STE", "STE check").
---

# Simplified Technical English (ASD-STE100, Issue 9) for stationa

Apply ASD-STE100 to text under `PRD/` (except `_research/`, which stays
informal). The full standard: https://www.asd-ste100.org (Issue 9 PDF is free).

## Before writing — load the wordlists

1. Read `PRD/ste/dictionaries/project.json` — our own extended vocabulary
   (technical nouns/verbs allowed beyond the STE core dictionary). Add a word
   there when the domain needs it (with the STE rule 1.5/1.12 category in
   mind); do not invent synonyms for words already approved.
2. Read `PRD/ste/dictionaries/unapproved.json` — words to never use, with the
   approved alternative.

## Writing rules (the practical set)

**Words**

- Use only approved words, our project vocabulary (technical nouns/verbs), or
  the exact technical names (slot addresses, topic names, component names,
  JSON field names). Code identifiers, topic trees, and quotes stay verbatim.
- One word, one meaning. Do not use a word with two meanings in one document.
- STE core word pairs — always write the right-hand word:
  ensure → make sure · shall/should → must · may/might/could → can ·
  utilize → use · obtain → get · perform → do · verify → check ·
  prior to → before · in order to → to · approximately → about ·
  assist → help · additional → more · attempt → try · monitor → check ·
  require → need · notify → tell · via → through.
- American English spelling (rule 1.14).
- Do not put -ing forms in verb positions (rule 3.5). "The operating
  frequency" (functioning as part of a noun) is OK; "the radio is tuning" is
  not — write "the radio tunes".

**Sentences**

- Procedural text: imperative, one command per sentence, maximum 20 words
  (rule 5.1/5.2). Descriptive text: maximum 25 words (rule 6.3).
- No semicolons (rule 8.1). Start a new sentence instead.
- No contractions (rule 4.2): write "do not", "cannot", "it is".
- No Latin abbreviations (GR-6): write "for example", "that is".
- Active voice in procedures (rule 3.6). Passive is legal only in descriptive
  text when nobody knows who does the action, and never in a WARNING/CAUTION.
- An article or demonstrative ("a", "the", "this") before each noun that needs
  one (rule 4.5). No omitted words (rule 4.2).
- Maximum 6 sentences per paragraph; one topic per paragraph.

**Safety text (section 7)**

- WARNING (people can die) and CAUTION (equipment can break), then the
  command, then the risk. Short: each part obeys the sentence rules.

## Checking

```bash
cd PRD/ste
python3 ste_check.py            # all PRD docs (excludes _research/)
python3 ste_check.py --summary  # counts only
python3 ste_check.py 06-safety.md
```

- ERROR findings must go to zero for the checked document.
- WARN findings: fix when possible; give the reason when a passive or long
  descriptive sentence stays (rule 3.6 "agent unknown", rule 6.3).
- When the checker flags a word that is a genuine domain term (for example
  "retained" in "retained message"), add it to
  `dictionaries/project.json` (nouns/verbs) with the category in mind —
  not to the unapproved list.
- Re-run until clean, then read the result once more for the rules the tool
  cannot see (one word one meaning, articles, active voice in procedures).

## Maintenance

The checker is a practical subset, not the copyrighted full dictionary. When
STE work shows a missing pair, add it to `unapproved.json` with the approved
alternative. Keep the two base-list errors fixed: `can` and `will` are
approved; do not re-add them.