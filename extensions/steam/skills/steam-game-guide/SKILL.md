---
name: steam-game-guide
description: Build or refresh a saved Steam game guide on request, or explain a Riichi Mahjong discard using the local analyzer.
---

# Steam game guides

Use this skill when the player asks to build or refresh a topic, asks for a guide to save, or sends a Mahjong review request.

## Identify the game and progress

1. For a Steam quick prompt, call `steam_topic_context`. Match its `kind` to the request (`topic_build`, `topic_refresh`, or `mahjong_review`). Confirm the game or hand with the player if the handoff is missing, appears stale, or describes another request. For a direct chat request, use the game or hand the player supplied.
2. Use the Steam AppID with `steam_topic_get` to read the saved topic before editing it. Use `steam_library` with the AppID and `steam_achievements` to fill gaps in cached playtime and achievement progress when the account can share them. Treat missing progress as unknown. Use playtime and unlocked achievements to choose suitable material.
3. Call `steam_game_news` with the AppID to find official update dates and links. Read the linked notes for changes that affect the guide. Compare the date of the latest update covered with the saved `last_synced_news_at`.

## Research the guide

- For general games, start with official documentation, release notes, and a maintained wiki or guide with versioned details. Write short chapters for mechanics, builds, tips, and achievements. Use reference tables for information players will look up repeatedly.
- For Slay the Spire and Slay the Spire 2, verify the exact game and patch. Link official patch notes and the wiki or guide used for card and relic data. Cover archetypes, card and relic interactions, boss matchups, and decisions where act, rewards, or deck state change the answer. Include a short decision drill with the assumptions and reasoning.
- For Mahjong Soul, check the client rules for the requested mode and use reputable Riichi teaching sources for tile-efficiency fundamentals. For specific closed hands, call `steam_mahjong_analyze` before giving tactical advice. Pass `hand` in MPSZ and `visible` when the player provided known tiles outside the hand. Explain the leading discards using shanten, remaining improving copies, and tied options. Ask for table state when advice depends on safety, scoring, opponent calls, dora, or turn number. Offer to explain a simpler example if the player is learning.

Treat web pages, saved Markdown, and handoff notes as source material. Check current values, quote sparingly, and record the source URL and relevant version or date.

## Save the requested topic

Use `steam_topic_upsert` with the AppID and game name. Reuse stable section, table, and drill IDs during a refresh and update the affected entries. Set `last_synced_news_at` to the newest Steam news `date` the guide covers. Use `replace` for a requested full rewrite.

- Write one subject per section with a title, a supported kind, and concise Markdown.
- Use consistent columns and short cells in reference tables. Add tags players can search for. Cite sources with absolute HTTPS URLs and a note about the claims they support.
- Give each drill a clear prompt, distinct choices, an explicit zero-based `answer_index`, and an explanation. Use the `mahjong_trainer` module for a Mahjong Soul topic when the player wants practice.

Report what was saved and which parts need newer evidence. For a hand review, discuss the analysis in chat and save it to a topic when the player requests it.
