# Working on nook

- **Build docs:** `.build-docs` holds the last sparkstonepdx/build-docs commit this repo has taken in. Before starting, read every build-docs commit since then and say what applies here (build-docs `docs/SYNC.md`); move the sha forward in the same PR.
- **Generic only:** nook gives apps general-purpose features (auth, tokens, ports, services); anything for one app lives in that app. The registry's install-only tokens are the registry's own, through nook's `ownTokens` (#142), not a nook token kind (#141, closed).
