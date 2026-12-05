# Audio

Builds on [voice](voice.md): the same STT/TTS provider and keys, plus voice messages, long-recording transcription and read-aloud for documents.

## Voice messages

- Composer record button (shown when `GET /api/voice/config` reports `audioMessages` and the browser can record). Up to 3 clips per message, 10 minutes each.
- `POST /api/audio` stores the clip in the object store and transcribes it. The clip stays *unattached* until a message is sent with `audioIds`; unattached clips are swept after 24h.
- The stored message text is the typed text plus `🎙️ <transcript>` per clip, so history, search and exports see the words. The model receives `[Voice message transcript] …`.
- `GET /api/audio/{id}/content` streams the clip to its owner (the transcript player fetches it on first play); `DELETE /api/audio/{id}` drops an unattached clip. Clips go with their conversation, project or account.

## Long recordings (podcasts, meetings, video)

- Audio and video files up to `TRANSCRIBE_MAX_BYTES` (100 MB) are accepted by chat attachments, the document library and project files, alongside the 20 MB document cap.
- They are queued like documents. The worker streams the original to ffmpeg, which splits it into `TRANSCRIBE_CHUNK_SECONDS` pieces (an input protocol whitelist of `file` blocks network inputs); each piece goes to STT with `verbose_json`.
- `documents.progress` (0-100) advances per chunk and is returned by the documents/attachments APIs; the UI shows it in chat, the Documents page and project files, with a retry for failures.
- The transcript is indexed in ~60 s windows headed by their start time (`[00:12:00]`), so citations point at a moment in the recording.
- Without ffmpeg only recordings the provider accepts whole (under its size limit) work; longer ones fail permanently with a clear error. `TRANSCRIBE_MAX_MINUTES` rejects longer recordings, and a provider rejection (bad format, too large) is permanent rather than retried.
- `TRANSCRIBE_ENABLED=false` (or no STT key) refuses media uploads with 415/503 and hides the attach option.

## Voices and read-aloud

- `VOICE_TTS_VOICES` lists the voices users may pick; Preferences → Voice stores the choice per browser (a server voice, or a browser voice when no server TTS). A stored voice the server no longer offers falls back to the default.
- Listen buttons appear on document artifacts and in the document/transcript viewer. Long text is split on paragraphs, headings and list items (code blocks are announced, not read), the next chunk is prefetched, and playback can be paused, skipped by section or stopped. Only one reader plays at a time.

## Metering and safety

- Transcription writes `stt` ledger rows (seconds → micro-USD via `VOICE_STT_USD_PER_MINUTE`); read-aloud writes `tts` rows. The budget gate runs before each provider call, including each chunk of a long recording; an over-cap user's job fails permanently with a budget message.
- Provider keys come from env only; nothing about the recording is logged beyond sizes and durations.
