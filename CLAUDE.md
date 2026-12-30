# Working on nook

- **Build docs:** `.build-docs` holds the last sparkstonepdx/build-docs commit this repo has taken in. Before starting, read every build-docs commit since then and say what applies here (build-docs `docs/SYNC.md`); move the sha forward in the same PR.
- **Generic only:** nook gives apps general-purpose features (auth, tokens, ports, services); anything for one app lives in that app. Tokens for an app's own access are made and checked by nook, but the app names the scopes and decides what each allows (`"tokens"` in `nook.json`): nook has no token kind or scope that's about one app.
