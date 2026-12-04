# Relix

Relix takes an iOS and Android app from a commit to the stores' review,
from one command line, for any project:

- a **version from git**, the same in both stores;
- the **native builds**, signed with the stores' keys (Xcode makes its own
  certificates and profiles; Gradle signs with your upload key);
- **uploads**, **TestFlight**, **Play tracks**;
- the **store listing and screenshots**, kept in your repository;
- **App Review submission**;
- **read-only reports** of where each store stands: review status, vitals,
  crashes, reviews.

One file per project, `.relix/config.toml`, holds everything it needs,
credentials included. `relix init` writes it.

It started as the release tooling of [hokm.online](https://hokm.online), a
Go game shipped on both stores, and keeps what that taught; see
[docs/store-review.md](docs/store-review.md).

```sh
go install ella.to/relix@latest
cd my-app
relix init               # finds what it can, asks the rest
relix doctor             # checks every setting and signs in to both stores
relix ios release --screenshots --submit
relix android release --track production --listing
```

## Commands

| Command | What it does |
| --- | --- |
| `relix init` | writes `.relix/config.toml` (see below) |
| `relix doctor` | checks settings, tools, keys, both stores and the store assets; changes nothing |
| `relix version [--write]` | the version this commit releases as; `--write` updates the version files |
| `relix ios release` | build → sign → upload → wait for processing → TestFlight groups |
| `  --screenshots` | ...then upload the screenshots to the version being prepared |
| `  --submit [-y]` | ...then attach the build and send the version to App Review |
| `  --no-wait` | stop after the upload |
| `relix ios build` | archive and sign only: checks the build and signing |
| `relix ios status` | versions, review submissions (and how long they have waited), subscriptions, builds, as Markdown |
| `relix ios screenshots [--dry-run]` | the screenshots alone |
| `relix ios submit [--build N] [--dry-run] [-y]` | a processed build to App Review |
| `relix android release` | build → sign → upload → track → send for review |
| `  --track T --status S --notes N` | override the config for this release |
| `  --listing` | send the store listing in the same edit |
| `relix android build` | build and sign the bundle only (a new app's first upload is by hand) |
| `relix android keystore` | make the upload key; its password goes into the config |
| `relix android listing [--dry-run]` | the store listing alone, for review |
| `relix android report [--days 28] [--format md\|json]` | releases, reviews, vitals, crashes, ANRs |

`--verbose` shows every line every tool prints. `--config` (or
`RELIX_CONFIG`) picks another config file.

Every run starts with a table of its settings (secrets hidden, missing ones
marked), numbers its steps, logs every API call and command with timings,
beats every 20 seconds while something slow works, and shows the last lines
of a command that failed. The whole run goes to `.relix/logs/`, each
command's output to a log of its own. Passwords and keys never reach the
screen or the logs.

## The project's files

```
my-app/
├── .relix/                      git-ignored by init: back it up in a password manager
│   ├── config.toml              everything (see config.toml.example)
│   ├── AuthKey_<KEY ID>.p8      App Store Connect API key
│   ├── upload.jks               Android upload key
│   ├── play-service-account.json
│   ├── logs/                    every run
│   └── build/                   archives, bundles, reports
└── store/                       committed: reviewed like code
    ├── ios/
    │   ├── iphone-6.9/*.png     1320×2868, required
    │   ├── iphone-6.5/*.png     1284×2778, optional
    │   ├── iphone-6.3/*.png     1206×2622, optional
    │   └── ipad-13/*.png        2064×2752, for iPad apps
    └── android/
        ├── listing/en-US/title.txt              ≤ 30 characters
        ├── listing/en-US/short-description.txt  ≤ 80
        ├── listing/en-US/full-description.txt   ≤ 4000
        ├── icon-512.png                         512×512
        ├── feature-graphic.png                  1024×500
        ├── phone/*.png                          2 to 8
        └── tablet-7/, tablet-10/                optional
```

Keys can live anywhere; the config points at them (relative paths are from
the project, `~/` is home). Screenshots and icons may be any PNG: Relix
sends them as 8-bit RGB without alpha, which Play requires, and leaves a
set alone when the store already has the same pictures in the same order.

[`config.toml.example`](config.toml.example) is a full config, every
setting explained.

## Versions

| | Example | Where |
| --- | --- | --- |
| version | `2026-12-04-1a2b3` | the date and commit: Android's versionName |
| store version | `2026.12.4` | the App Store's version (CFBundleShortVersionString) |
| build | `412` | the commit count + `version.build_offset`: CFBundleVersion and versionCode |

Commit before each release: the build number is the commit count, and both
stores refuse a number already used. Many uploads a day are fine; a second
App Store *release* on the same day needs `RELIX_STORE_VERSION=2026.12.5`.
`RELIX_BUILD` overrides the build. A project whose stores already have
higher numbers than its history sets `version.build_offset`; `relix doctor`
says by how much.

How the version reaches the apps:

- **iOS:** the archive gets `MARKETING_VERSION` and `CURRENT_PROJECT_VERSION`
  as build settings, which works when Info.plist uses
  `$(MARKETING_VERSION)` and `$(CURRENT_PROJECT_VERSION)` (Xcode's default).
  `ios.version_file` also writes them to an `.xcconfig`. The archive is
  checked for the right numbers either way.
- **Android:** Gradle gets the properties `relix.versionName` and
  `relix.versionCode`; take them in `app/build.gradle`:

  ```groovy
  defaultConfig {
      versionCode((project.findProperty('relix.versionCode') ?: '1') as Integer)
      versionName(project.findProperty('relix.versionName') ?: 'dev')
  }
  ```

  or set `android.version_file` to a `.properties` file the build reads.
- **Hooks** (`hooks.before_ios`, `hooks.before_android`) get
  `RELIX_VERSION`, `RELIX_STORE_VERSION`, `RELIX_BUILD` and
  `RELIX_PLATFORM`, e.g. `make ios ENV=production BUILD=$RELIX_BUILD` to
  build a Go library with gomobile or ebitenmobile first.

## Signing

- **iOS:** automatic, through the API key. Xcode makes or renews the
  distribution certificate and the App Store profile itself
  (`-allowProvisioningUpdates`); nothing is set up in Keychain or on the
  developer site. The key needs the **Admin** role.
- **Android:** the bundle is signed with your upload key through Android
  Studio's own signing properties (`android.injected.signing.*`), passed in
  the environment so no password shows in a process list. `build.gradle`
  needs no signing code, and must not set its own `signingConfig` for
  release (Relix checks who signed the bundle). Play re-signs the app with
  its own key (Play App Signing).

## One-time setup: Apple (about 30 minutes)

1. **Apple Developer Program** ($99 a year).
2. **API key.** https://appstoreconnect.apple.com/access/integrations/api →
   the Account Holder presses *Request Access* once → **Team Keys → +**,
   access **Admin**. Note the **Issuer ID** (above the list) and **Key ID**,
   and **download** `AuthKey_<KEY ID>.p8`: it downloads only once. Put it in
   `.relix/`.
3. **The app record.** `relix ios release` registers the bundle ID; the app
   itself can't be made through the API: https://appstoreconnect.apple.com/apps
   → **+ → New App** → iOS, the name, the primary language, the bundle ID, a
   SKU. The bundle ID can never change once the app ships.
4. `relix init`, `relix doctor`.
5. **Once per app, in App Store Connect:** the description, keywords,
   support and privacy policy URLs, age rating, App Privacy answers, price,
   and sign-in details for App Review if the app has accounts.
   TestFlight → Test Information once, for external testers.

## One-time setup: Google Play (about 45 minutes, plus Google's waits)

1. **Play Console account** ($25 once). Google verifies your identity,
   which can take days. A new *personal* account must run a closed test
   with **12 testers for 14 days** before production opens
   (`--track alpha`); organisation accounts are exempt.
2. **Upload key:** `relix android keystore`. Back up `.relix/`.
3. **The app:** Play Console → **Create app**. Keep Play App Signing on.
4. **The first bundle, by hand** (Google requires it): `relix android
   build`, then Testing → Internal testing → Create new release → upload
   the `.aab` it printed → roll out.
5. **Service account**, so Relix can upload:
   - https://console.cloud.google.com → a project → APIs & Services →
     Library → **Google Play Android Developer API** → Enable (and the
     **Google Play Developer Reporting API**, for `relix android report`).
   - IAM & Admin → **Service accounts** → Create (no roles) → Keys → Add
     key → **JSON** → `.relix/play-service-account.json`.
   - Play Console → **Users and permissions** → Invite new users → the
     service account's email → the app → *Release apps to testing tracks*,
     *Release to production*, *Manage store presence* (for the listing) and
     *View app information*. Access can take up to a day to start working.
6. `relix doctor`.
7. **In the Play Console, which the API can't do:** Data safety, content
   rating, App access (a review account if there's a sign-in), target
   audience, ads, the privacy policy URL, the account deletion URL.

## CI

Without the `.relix/` folder, give the secrets in the environment (they
win over the file) and commit a config without them:

| Variable | Instead of |
| --- | --- |
| `RELIX_ASC_KEY` | the `.p8` file's contents |
| `RELIX_ASC_KEY_ID`, `RELIX_ASC_ISSUER_ID` | `ios.api.*` |
| `RELIX_KEYSTORE_BASE64` | the upload key: `base64 < upload.jks` |
| `RELIX_KEYSTORE_PASSWORD`, `RELIX_KEY_PASSWORD` | `android.signing.*` |
| `RELIX_PLAY_SERVICE_ACCOUNT` | the JSON's contents |
| `RELIX_PLAY_TRACK` | `android.track` |
| `RELIX_CONFIG` | where the config is |

iOS needs a macOS runner with Xcode.

## Reviews

Stores reject builds for reasons that have little to do with the code.
[docs/store-review.md](docs/store-review.md) is the checklist that came out
of shipping hokm.online: review accounts, account deletion, payments rules,
testing on real devices, screenshots, what to do when a review waits for
weeks, and how to appeal a suspension.

## Developing Relix

```sh
go test ./...
go build -o relix . && ./relix --help
```

[AGENTS.md](AGENTS.md) maps the code.
