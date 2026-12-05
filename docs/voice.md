# Voice

- **Dictation**: browser speech recognition when available; otherwise (Firefox/Safari) audio is recorded locally and sent to `POST /api/voice/transcribe` (server STT).
- **Read aloud**: per-message play button. Uses `POST /api/voice/speech` (server TTS) when configured, else the browser's `speechSynthesis`. Long messages are chunked client-side.
- **Voice mode** (headphones button): listen → send → read the reply → listen again. Speaking over the reply interrupts it. Use headphones: with open speakers the mic can hear the reply and interrupt it.
- `GET /api/voice/config` reports `{stt, tts, maxTTSChars}`; endpoints answer 503 when unconfigured and the UI hides/falls back.
- **Metering**: each successful call writes a ledger row (`kind` = `stt`/`tts`, estimated tokens, micro-USD from `VOICE_STT_USD_PER_MINUTE` / `VOICE_TTS_USD_PER_M_CHARS`), so voice counts toward daily/monthly budgets. Suspended or over-cap users get 403/429 before any provider call. The gate is a pre-check (no reservation), so one in-flight request can overshoot a cap slightly.
- Configuration: see the `VOICE_*` block in `.env.example`.
