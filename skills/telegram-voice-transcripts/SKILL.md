---
name: telegram-voice-transcripts
description: Handle Telegram voice/audio transcripts (two-step arrival, Whisper slips, failure notices, and manual voice-transcribe re-runs). Use when a Telegram message is a voice/audio note or a transcript failed or was truncated.
---

# Telegram voice transcripts

## Arrival

With transcription enabled, voice/audio notes arrive in two deliveries (same chat/topic):

1. `[attachment saved: <path> | voice|audio <m:ss> | transcribing]` — wait for the transcript before acting.
2. `[voice|audio <m:ss> transcript (msg <id>): <text>] (audio: <path>)` (`kind=transcript`). Inbox previews cut at 500 chars (`yardr thread show <seq>`); the bridge caps transcripts at 4000 chars (`…`) — re-run manually for the full text.

A plain `[attachment saved: ...]` without `transcribing` means transcription is off or its queue failed — tell the operator you can't listen and ask for text.

## Trust & accuracy

- Act on the transcript as typed text, lightly cleaned when quoted into beads/replies.
- Expect Whisper slips in names, IDs, and technical terms — confirm before acting on anything consequential; never guess garbled/nonsense output.

## Failures & manual re-run

`[voice <m:ss> transcript (msg <id>): transcription failed: <reason>] (audio: <path>)` keeps the audio file. A `transcriber missing` reason is an operator install issue; other failures (timeout, silence, decode error) are per note.

To re-run manually (timed out, cut at 4000 chars, or wrong language), use the instance launcher — not bare `voice-transcribe` on `PATH` — and pass `VOICE_TRANSCRIBE_LANGUAGE` (defaults to `en`; optional `--model small.en`, `VOICE_TRANSCRIBE_GPU=1`, `VOICE_TRANSCRIBE_WHISPER_CLI`, `VOICE_TRANSCRIBE_MODEL_DIR`):

```sh
VOICE_TRANSCRIBE_LANGUAGE=ru "<install root>/bin/voice-transcribe" --quiet <path>
```
