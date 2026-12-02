# transcribe testdata

`verbose_json_de.json` and `verbose_json_en.json` are **hand-built** from the
documented OpenAI `POST /v1/audio/transcriptions` `response_format=verbose_json`
schema, not recorded from a live engine: no speaches (or other
OpenAI-compatible whispering server) container was available on the machine
that wrote this package. They keep the fields a real answer carries (`task`,
`language`, `duration`, `text`, and per-segment `id`/`start`/`end`/`text`/
`tokens`/`temperature`/`avg_logprob`/`compression_ratio`/`no_speech_prob`),
so the parser is exercised against what a server such as
`ghcr.io/speaches-ai/speaches` returns for a German and an English clip.

If you have such a container, re-record them with:

```sh
curl -s http://127.0.0.1:8000/v1/audio/transcriptions \
  -F model=Systran/faster-whisper-large-v3-turbo \
  -F response_format=verbose_json \
  -F file=@clip-de.wav > verbose_json_de.json
```

and keep the language detection and segment times as recorded. `client_test.go`
only depends on the documented shape, not on the exact words.
