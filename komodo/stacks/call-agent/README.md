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
2. Komodo variables/secrets (the Gemini key is the shared `GEMINI_API_KEY`):
   `CALL_AGENT_OWNER_NAME` (how the agent names you), `CALL_AGENT_OWNER_EMAIL`,
   `CALL_AGENT_OIDC_CLIENT_ID`, `CALL_AGENT_OIDC_CLIENT_SECRET`.
3. Merge to `main`. In the UI pick a rehearsal mode: the other side is played by a
   model, or typed by you.

## Phone line

Enabled in `komodo/stacks.toml` (`PHONE_ENABLED`, `COMPOSE_PROFILES = phone`). Komodo
secrets: `CALL_AGENT_AMI_SECRET` (any long random string) and `CALL_AGENT_TELEKOM_NUMBER`
(`+49...`).

No password is configured: Asterisk registers as `anonymous@t-online.de` and Telekom
identifies the home access line itself. If registration is rejected, add
`TELEKOM_AUTH_USER` and `TELEKOM_PASSWORD` to the stack environment, from the Telekom
"Zugangsdaten" letter or the e-mail login.

The app logs `telephone line` with the registration state on every change, and the page
"Новый звонок" shows it. Incoming calls are left ringing, never answered or declined.
Make the first real call to a number you control.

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
  second Asterisk only. The settings follow a 2025 guide citing Telekom's 1TR119
  (<https://mg.guelker.eu/blog/2025/voip-telekom.html>): TLS 1.2, SDES-SRTP over UDP, no
  `mediasec` since 2024, registration refresh under 600 s, no port forwarding. That guide
  runs Asterisk on the router; here it sits behind NAT, which is the untested part.
- **Gemini.** Models are `gemini-live-1` (Google's recommended production Live model) and
  `gemini-3.8-flash`; prices in `app/main.go` are from the price list of 2027-01-02. The
  cost shown is an estimate. On start-up the app opens one short Live session and logs
  `gemini live check passed` or the error.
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

Logs contain call ids, results, durations and costs: no numbers, names or transcripts. For
phone calls they also show how the other side's audio arrived (`callee speech`, `model
heard` with a character count, `model interrupted`, `callee audio` totals).

Roll back: revert the merge commit (the deploy workflow removes the stack; the `data`
volume stays).
