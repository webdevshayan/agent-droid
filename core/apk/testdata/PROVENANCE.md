# Test fixture provenance — fdroid-client-2000053.apk

Zero-trust rule (issue #9, claims/2026-12-09-b2.md): APKs only from official,
verifiable sources. This fixture is the official F-Droid client build, fetched
from f-droid.org's own package repo (the project's official distribution
channel) on 2026-12-09 (block 3) and again 2026-12-10 (block 1).

- Source URL: https://f-droid.org/repo/org.fdroid.fdroid_2000053.apk
- Package: org.fdroid.fdroid, versionName 2.0.3, versionCode 2000053
- Size: 12,774,751 bytes
- SHA-256: dac55a0d17b1edf7e7286b48cfbd70c7c52fbb32a00af062c68830a437c47959
- License: GPL v3+ (redistribution permitted)
- Same artifact the spike claim measured: sha256 prefix `dac55a0d17b1edf7`
  recorded in agents-db claims/2026-12-09-b2.md matches byte for byte.

The contract tests pin this hash and size; a fixture that does not match is
a supply-chain failure, so the tests refuse to run against a swapped file.

Never replace this fixture with a sideload mirror download. If the fixture
must change, re-fetch from f-droid.org, re-measure, and update every pinned
number in this file and in the tests in the same commit.
