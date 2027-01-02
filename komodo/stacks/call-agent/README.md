# call-agent

Makes phone calls to German organisations on the owner's behalf: plan, approval, live
transcript, takeover, summary. `https://calls.ravil.space`, PocketID sign-in, owner only.

```
browser ── Traefik ── call-agent (Go) ── wss ── Gemini (Live + text)
                          │ AMI + AudioSocket (private network)
                       Asterisk ── TLS/SRTP ── tel.t-online.de
```

LiveKit (server, SIP bridge, Redis, Python agent) was considered and dropped: with one
call at a time Asterisk can hand the audio straight to the Go service.

## First start (rehearsal only, no phone)

1. PocketID: create an OIDC client, callback `https://calls.ravil.space/auth/callback`,
   restricted to your user.
2. Komodo variables/secrets: `CALL_AGENT_GEMINI_API_KEY` (paid-tier key),
   `CALL_AGENT_OWNER_NAME` (how the agent names you), `CALL_AGENT_OWNER_EMAIL`,
   `CALL_AGENT_OIDC_CLIENT_ID`, `CALL_AGENT_OIDC_CLIENT_SECRET`.
3. Merge to `main`. In the UI pick a rehearsal mode: the other side is played by a
   model, or typed by you.

## Enabling the phone line

Add to the stack environment in `komodo/stacks.toml`, and create the secrets in Komodo:

```
PHONE_ENABLED = true
COMPOSE_PROFILES = phone
AMI_SECRET = [[CALL_AGENT_AMI_SECRET]]              # any long random string
TELEKOM_NUMBER = [[CALL_AGENT_TELEKOM_NUMBER]]      # +49...
TELEKOM_AUTH_USER = [[CALL_AGENT_TELEKOM_AUTH_USER]]
TELEKOM_PASSWORD = [[CALL_AGENT_TELEKOM_PASSWORD]]
```

The page "Новый звонок" shows whether the line is registered. Make the first real call
to a number you control.

## Rules the code enforces

- Only German landline, mobile and 0800 numbers. Emergency, short, premium,
  shared-cost, 0700 and international numbers are refused (`app/number.go`).
- Every call needs its own approved plan. One call at a time, 10 a day, 10 minutes
  each, estimated Gemini spend up to `MONTHLY_BUDGET_USD` (`compose.yaml`).
- Nothing said is stored until the other side agrees. On refusal nothing is stored and
  you can take over. No audio is ever recorded. A takeover cuts the model off.
- Calls are deleted after the retention period (90 days, changeable in the UI).

## Known limitations

- **Not verified against Telekom.** Registration, SRTP and audio are tested against a
  second Asterisk only. Telekom-specific needs (e.g. `mediasec` headers, the auth user
  format, NAT handling of RTP) may require changes.
- **Gemini Live not exercised with a real key.** Model ids and prices are defaults in
  `compose.yaml` / `app/main.go`; check them against the current price list. The cost is
  an estimate.
- DTMF is sent (verified towards an echoing callee), but did not arrive at a test
  callee that only listened. Check a real phone menu before relying on it. Keys pressed
  by the other side are not reported to the app.
- Consent: the audio reaches Gemini before the other side answers the consent question,
  and the live view shows it; neither is stored by this app. Gemini's own retention
  terms apply. This is not legal advice on §201 StGB.
- The nightly backup keeps deleted calls until the backup itself expires.
- Sign-ins end when the container restarts.

## Tests

```sh
(cd app && go test -race ./...)   # logic, limits, consent, access, AMI/AudioSocket
./asterisk/test/run.sh            # real Asterisk: TLS registration, SRTP call, DTMF
```

Logs contain call ids, results, durations and costs: no numbers, names or transcripts.

Roll back: revert the merge commit (the deploy workflow removes the stack; the `data`
volume stays).
