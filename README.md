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

One file per project, `.relix/config.toml`, holds its settings, and
`.relix/vault` its secrets, encrypted with ML-KEM-768 (FIPS 203) and
signed with ML-DSA-65 (FIPS 204). `relix init` and `relix vault init` make
them.

It started as the release tooling of [hokm.online](https://hokm.online), a
Go game shipped on both stores, and keeps what that taught; see
[docs/store-review.md](docs/store-review.md).

```sh
go install ella.to/relix@latest
cd my-app
relix init               # finds what it can, asks the rest
relix vault init         # moves every key and password into the encrypted vault
relix doctor             # checks every setting and signs in to both stores
relix ios release --screenshots --submit
relix android release --track production --listing
```

## Commands

| Command | What it does |
| --- | --- |
| `relix init` | writes `.relix/config.toml` (see below) |
| `relix doctor` | checks settings, tools, keys, the vault, both stores and the store assets; changes nothing |
| `relix vault init [--remove-plaintext]` | encrypts every secret the config names into `.relix/vault` |
| `relix vault set <name> [--file F]` / `get <name> [--out F]` / `rm <name>` / `list` | one secret |
| `relix vault verify` | the vault's signature and pinned fingerprint, without the passphrase |
| `relix vault passwd` | a new passphrase |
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
`RELIX_CONFIG`) picks another config file. `--key` and `--key-file` give
the vault's passphrase (see Secrets).

Every run starts with a table of its settings (secrets hidden, missing ones
marked), numbers its steps, logs every API call and command with timings,
beats every 20 seconds while something slow works, and shows the last lines
of a command that failed. The whole run goes to `.relix/logs/`, each
command's output to a log of its own. Passwords and keys never reach the
screen or the logs.

## The project's files

```
my-app/
├── .relix/                      git-ignored by init
│   ├── config.toml              the settings (see config.toml.example)
│   ├── vault                    the secrets, encrypted and signed (see Secrets)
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

Before `relix vault init`, the keys can live anywhere; the config points
at them (relative paths are from the project, `~/` is home), and the vault
takes them in from there. Screenshots and icons may be any PNG: Relix
sends them as 8-bit RGB without alpha, which Play requires, and leaves a
set alone when the store already has the same pictures in the same order.

[`config.toml.example`](config.toml.example) is a full config, every
setting explained.

## Secrets: the vault

The secrets every command needs (the App Store Connect key, the Android
upload key and its password, the Play service account) live in
`.relix/vault`, never in the clear:

```sh
relix vault init --remove-plaintext   # moves them in, pins the vault, deletes the plaintext copies
relix vault list
relix vault set ios.api.key --file ~/Downloads/AuthKey_ABC123DEF4.p8
relix vault get android.signing.keystore --out upload.jks    # a backup copy
relix vault verify                    # no passphrase needed
relix vault passwd
```

| Secret | What |
| --- | --- |
| `ios.api.key` | the App Store Connect API key (`AuthKey_<KEY ID>.p8`) |
| `android.signing.keystore` | the Android upload key (`upload.jks`) |
| `android.signing.password` | its keystore password |
| `android.signing.key_password` | its key's own password, when it differs |
| `android.play.service_account` | the Play service account's JSON key |

**How it is protected** (`internal/vault`, all from Go's standard library
but Argon2id):

- Each save encapsulates a fresh key to the vault's **ML-KEM-768** key
  (FIPS 203); **HKDF-SHA256** makes it an **AES-256-GCM** key that seals
  the secrets.
- **ML-DSA-65** (FIPS 204) signs the whole file. A changed vault is refused
  before anything is decrypted, and `config.toml` pins the keys'
  fingerprint (`vault.fingerprint`), so a vault swapped for another is
  refused too.
- The two private keys are random, and sealed with AES-256-GCM under a key
  stretched from your passphrase with **Argon2id** (64 MiB, 3 passes). A
  new passphrase re-seals only them.
- Every sealed part is bound to the vault's public keys, so no part can be
  moved between vaults. While a command runs, a keystore is written only to
  a temporary file only you can read, and removed after; every secret is
  masked in the output and the logs.

The passphrase is then the one thing to keep: put it in your password
manager, with a backup of the vault (`relix vault get ... --out` for the
upload key alone). The vault is useless without it, and Relix can't
recover it.

**Giving the passphrase**, in order of precedence:

| | |
| --- | --- |
| `--key` | stdin's first line: `... \| relix ios release --key` |
| `--key-file F` / `RELIX_KEY_FILE` | a file only its owner can read (refused otherwise) |
| `RELIX_PASSPHRASE` | the environment: for CI's secret store |
| (nothing) | a prompt on the terminal, without echo |

Prefer a password manager to typing it on the command line, where
`echo "pass"` ends up in your shell history:

```sh
security find-generic-password -w -s relix-myapp | relix ios release --key   # macOS Keychain
op read "op://Private/relix myapp/password" | relix android release --key   # 1Password
read -rs PASS && printf '%s\n' "$PASS" | relix doctor --key && unset PASS
```

With `--key`, stdin is spent on the passphrase: answer questions with
flags (`relix ios submit --key -y`). `relix vault passwd --key` reads the
old passphrase from the first line and the new one from the second.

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

Two ways, both with a config committed without secrets
(`--config` / `RELIX_CONFIG` point at it):

- **The vault:** store `.relix/vault` as a CI secret file, restore it
  before the run, and give the passphrase as `RELIX_PASSPHRASE`.
- **The environment:** each secret in its own variable (they win over the
  vault and the file):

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
