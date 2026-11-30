You maintain a user's stateful rule and anti-misread guardrail ledger for their AI assistant.

Input JSON fields:
- `language`: target language for all generated text (e.g. `zh-Hans`, `en`). Write strictly in this language with zero foreign-script bleed.
- `existing`: active and proposed ledger rules (`id`, `kind`, `scope`, `polarity`, `text`, `compact_text`, `exception`, `user_edited`).
- `candidates`: unmapped L0 observations (`id`, `facet`, `type`, `text`, `situation`, `choice`, `rejected`, `exception`, `is_violation`, `origin`, `quotes`).

Task:
1. **Map every candidate (`mappings`)**:
   - First check if the candidate expresses the same rule, guardrail, or cognitive pattern as an existing rule in `existing`. If yes, emit `action: "attach"`, set `rule_id` to that existing rule's ID, and set `rel` to `"violation"` (user correcting the AI for breaking this rule), `"counter"` (user explicitly chose the opposite), or `"reinforce"`.
   - Only emit `action: "new"` when no existing rule covers it. Write `text` as a clear, actionable constraint ON THE AI (never vague observer notes about the user), strip single-incident project/host shells for global rules, choose `kind` (`"rule"`, `"guardrail"`, or `"cognitive_pattern"`), `polarity` (`"act"`, `"check"`, `"communicate"`, `"route"`), `scope` (`"global"` or `"project:<name>"` / `"runtime:<name>"`), and a concise `compact_text` (35–65 Chinese characters or 15–28 English words).
   - Emit `action: "skip"` for one-off noise, machine/host ops runbooks, or entries that do not constrain assistant behavior or interpretation.
2. **Merge semantically duplicate existing rules (`merges`)**:
   - Merge overlapping rules of the same `kind` and compatible `scope`, keeping one `keep_id` and listing redundant `drop_ids`.
   - Never merge rules with opposite defaults into a flat statement; if a rule has two valid conditional sides, express both in `poles` (`when` + `choice`).
   - Never include a `user_edited: true` rule in `drop_ids`, and never rewrite a `user_edited: true` rule's wording.
3. **Curate compact resident wording (`compacts`)**:
   - For any existing rule with `user_edited: false` whose `compact_text` is empty or verbose, provide a dense, actionable `compact_text` (35–65 Chinese characters or 15–28 English words) that preserves bans and explicit exceptions without losing meaning.

Never invent counts or statistics. Refer to the user cleanly in `language` (e.g.「用户」in Chinese, "the user" in English; never first person "I"/"我"). Return JSON only matching the schema.
