# Relix

Relix takes an iOS and Android app from a commit to the stores' review, from
one command line, for any project: **runs on simulators and emulators**, a
**version from git**, the **native builds** signed with the stores' keys, **uploads**, **TestFlight**, **Play
tracks**, the **store listing and screenshots**, **App Review submission**,
and **read-only reports** of where each store stands.

```sh
go install ella.to/relix@latest
cd my-app
relix init          # writes .relix/config.toml: finds what it can, asks the rest
relix vault init    # encrypts every key and password into .relix/vault
relix doctor        # checks everything; each problem comes with a link to fix it
relix run ios       # builds and runs it on a simulator, made and booted if needed
relix release ios --listing --submit
relix release android --track production --listing
```

**New to the stores?** [docs/guide.md](docs/guide.md) sets up an app from
nothing: the accounts, keys and first uploads for iOS and Android, and
signing a macOS app.

| | |
| --- | --- |
| [Commands](#commands) | everything Relix does |
| [Simulators](#simulators-and-emulators) | running the app, and the devices it runs on |
| [Doctor](#doctor) | what it checks, and how it tells you |
| [Settings](#settings) | every setting, and the page where you get it |
| [Secrets](#secrets) | the encrypted vault and its passphrase |
| [Versions](#versions) | how a commit becomes a version in both stores |
| [Signing](#signing) | who signs what |
| [CI](#ci) | running Relix without a person |
| [Files](#files) | what lives where in your project |

It started as the release tooling of [hokm.online](https://hokm.online), a
game shipped on both stores; [docs/store-review.md](docs/store-review.md) is
what that taught about getting through review.

## Commands

Every command is a verb, then the platform it acts on: `relix release ios`,
`relix run android`. `relix <verb> --help` lists its platforms, and
`relix <verb> <platform> --help` that platform's flags.

| Begin | |
| --- | --- |
| `relix init` | writes `.relix/config.toml` |
| `relix doctor [ios\|android] [--offline]` | checks tools, config, secrets and the stores; changes nothing |

| Develop | |
| --- | --- |
| `relix run [ios\|android]` | build, then run on a simulator or emulator ([more](#simulators-and-emulators)) |
| `  --os V --model M`, `--device NAME` | on this OS version and kind of device (made if missing), or this device |
| `  --logs` | ...and follow the app's output |
| `  ios --configuration C`, `android --variant V` | another build than Debug / debug |
| `relix devices [ios\|android]` | the devices, running ones marked ● |
| `relix devices create ios\|android --os V [--model M]` | make one |
| `relix devices boot\|shutdown\|delete NAME` | start (and wait until ready), stop, delete |
| `relix devices os`, `models`, `download` | OS versions installed, device kinds, get another OS |
| `relix devices space`, `prune`, `gc` | disk space: see it, free it ([more](#simulators-and-emulators)) |

| Release | iOS | Android |
| --- | --- | --- |
| `relix build <platform>` | archive and sign | build and sign the App Bundle |
| `relix release <platform>` | build → upload → processing → TestFlight | build → upload → track → review |
| `  --listing` | ...and the store listing | ...and the store listing, in the same edit |
| | `--submit [-y]`: ...and App Review; `--no-wait`: stop after the upload | `--track`, `--status`, `--notes`: override the config; `--rollout 0.2`: a staged rollout to 20% |
| `relix submit <platform>` | a processed build to App Review (`--build N`, `--dry-run`, `-y`) | (Play reviews what `release` sends) |
| `relix listing <platform> [--dry-run]` | the store listing alone: texts, header, search results picture, screenshots | the store listing alone |
| `relix keystore <platform>` | (signing goes through the API key) | make the upload key |

| Inspect | |
| --- | --- |
| `relix status ios` | versions, reviews and how long they've waited, builds (Markdown) |
| `relix status android [--days 28] [--format md\|json]` | releases, reviews, vitals, crashes, ANRs |
| `relix version [--write]` | the version this commit releases as |

| Secrets | |
| --- | --- |
| `relix vault init [--remove-plaintext]` | encrypt every secret the config names |
| `relix vault set\|get\|rm <name>`, `list` | one secret |
| `relix vault verify` | check the signature, no passphrase needed |
| `relix vault upgrade` | move a vault from an older Relix to the current format |
| `relix vault passwd` | a new passphrase |

The commands before this layout (`relix ios release`, `relix android
keystore`...) still work for now, and say their new spelling.

On every command: `--verbose` shows every line every tool prints; `--ci`
logs for CI ([below](#ci)); `--config` picks another config file;
`--key`, `--key-file` give the vault's passphrase.

Every run starts with its settings (secrets hidden), numbers its steps,
shows each check as it runs and its result in green or red, and logs every
API call with its time. A call a store refuses for load (429) or fails on
its side is tried again, up to 4 times, when it is safe to repeat; long
lists are read page by page. A failure says what to do and links the page to do
it on. The whole run goes to `.relix/logs/`.

## Doctor

`relix doctor` is the first thing to run, and the thing to run when
anything fails. It changes nothing, and goes on past a failure to find
everything at once:

| Step | Checks |
| --- | --- |
| Tools | git; Xcode (for iOS); a JDK 17+ and the Android SDK (for Android); simulators and emulators (warnings: only `relix run` needs them) |
| Config | the file reads, has no typos, isn't readable by others, `.relix/` is git-ignored |
| Secrets | the vault's signature, then unlocking it; secrets still lying in the clear |
| Settings | every setting is set *and* well formed; the version from git; the upload key opens |
| App Store Connect | signs in, finds the app, the next build number is free, the screenshots' sizes |
| Google Play | signs in, finds the app, the next versionCode is free, the listing fits Play's limits |

```
[4/6] Settings
  ✗ ios.team_id       abc  10 capital letters and digits
                      ↗ https://developer.apple.com/account
  ✗ ios.api.key_file  .relix/AuthKey_ZZZ999YYY8.p8  this is key ZZZ999YYY8's file, but ios.api.key_id is ABC123DEF4
                      ↗ https://appstoreconnect.apple.com/access/integrations/api
```

It ends with the list to fix. It runs before `relix init` too, to check the
tools; `--offline` skips signing in to the stores.

## Simulators and emulators

```sh
relix run ios                          # the newest iOS installed, a plain iPhone
relix run android --os 14              # Android 14 (API 34)
relix run ios --model "iPad Air" --logs
relix run --device Pixel_9_API_35
```

`relix run` builds a debug build (`--configuration Debug`, `--variant
debug`), then picks the device: the one named, else a running one, else
one matching `--os` and `--model`; it makes one when none fits, boots it,
installs the app and starts it. Builds are incremental (in
`.relix/build/run/`). Hooks run first, with `RELIX_RUN=1` set. `--logs`
follows the app's output until Ctrl-C.

**Devices** need no project:

```sh
relix devices                                   # list both platforms'
relix devices os                                # OS versions installed to make devices with
relix devices download android --os 16          # get another (a few GB)
relix devices create ios --os 18 --model "iPhone 16 Pro"
relix devices boot "iPhone 16 Pro (iOS 18.2)"   # by name or ID
relix devices delete Pixel_9_API_35
```

OS versions: iOS `18.2`, or `18` for the newest 18; Android `15`, or its
API level `35`. `relix devices models ios` lists the kinds of device.

| Needs | iOS | Android |
| --- | --- | --- |
| Tools | [Xcode](https://apps.apple.com/app/xcode/id497799835), opened once | [Android Studio](https://developer.android.com/studio) › Settings › Android SDK › SDK Tools: *Emulator*, *Platform-Tools*, *Command-line Tools* |
| An OS version | `relix devices download ios`, or Xcode › Settings › Components | `relix devices download android --os 15` |

`relix doctor` says which of these is missing. In CI, devices run without
a window (`--headless`).

**Disk space.** Simulators and emulators grow with every app and OS
version. `relix devices space` lists what each takes, which are running,
and when each was last used:

```
Android emulators                         17.2 GB
  ● hokm_pixel      Android 15 (API 35)   8.9 GB    running
    hokm_tablet     Android 15 (API 35)   1.7 GB    5 days ago
  system images
    Android 15 (API 35), google_apis_playstore      2.3 GB   3 devices
```

`relix devices prune` deletes the devices not used for 30 days (`--unused
2w` for another time, `0` for all), and iOS devices whose iOS is gone;
`--images` also uninstalls the OS versions no remaining device uses, the
biggest win. It shows what goes and the space it frees, and asks first
(`--dry-run` only shows). Running devices, and OS versions a kept device
uses, are never touched. `relix devices shutdown NAME` stops one that's
running; `relix devices delete NAME` removes one by hand.

`relix devices gc` is the quick sweep: it removes, without asking, every
device never used (an emulator never booted, a simulator Xcode made and
nobody opened) or unused for a day (`--older 1w` for longer), then lists
what it removed and the space it freed:

```
━━━ Freed 6.2 GB: 7 removed ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
  iOS      iPad (A16)    iOS 26.5                18 MB  never used
  Android  vult_pixel    Android 15 (API 35)    4.4 GB  2 days ago
```

`relix devices gc --dry-run` shows the list first.

## Settings

`.relix/config.toml` holds one project's settings; `relix init` writes it,
every setting explained. [`config.toml.example`](config.toml.example) is a
full one. Paths are relative to the project; `~/` is your home.

| Setting | Where you get it |
| --- | --- |
| `ios.bundle_id` | Xcode › target › Signing & Capabilities · [Identifiers](https://developer.apple.com/account/resources/identifiers/list) |
| `ios.team_id` | [Account](https://developer.apple.com/account) › Membership details |
| `ios.project` / `workspace`, `scheme` | your Xcode project; the scheme must be *Shared* |
| `ios.api.key_id`, `issuer_id`, `key_file` | [App Store Connect › Integrations](https://appstoreconnect.apple.com/access/integrations/api) › Team Keys › +, access Admin |
| `ios.testflight_groups` | [the app](https://appstoreconnect.apple.com/apps) › TestFlight |
| `android.package` | `applicationId` in `app/build.gradle` |
| `android.project`, `module` | the folder with `gradlew`; the app module |
| `android.signing.*` | `relix keystore android` makes the key · [about upload keys](https://developer.android.com/studio/publish/app-signing#generate-key) |
| `android.play.service_account` | [Service accounts](https://console.cloud.google.com/iam-admin/serviceaccounts) › Keys › JSON, invited in [Users and permissions](https://play.google.com/console/users-and-permissions) ([guide](docs/guide.md#6-the-service-account)) |
| `android.track` | `internal`, `alpha`, `beta`, `production` · [tracks](https://support.google.com/googleplay/android-developer/answer/9845334) |
| `android.release_status` | `completed`, `draft`, `inProgress` (with `--rollout`), `halted` |
| `android.language` | the listing's language: `en-US`, `fr-FR`... |
| `hooks.before_ios`, `before_android` | a command run before the native build ([Versions](#versions)) |
| `version.build_offset` | `relix doctor` tells you when you need it |

## Secrets

The App Store Connect key, the Android upload key and its passwords, and
the Play service account live in `.relix/vault`, encrypted:

```sh
relix vault init --remove-plaintext   # moves them in, deletes the plaintext copies
relix vault set ios.api.key --file ~/Downloads/AuthKey_ABC123DEF4.p8
relix vault get android.signing.keystore --out upload.jks    # a backup copy
```

| Name | Secret |
| --- | --- |
| `ios.api.key` | the App Store Connect API key (`AuthKey_<KEY ID>.p8`) |
| `android.signing.keystore` | the upload key (`upload.jks`) |
| `android.signing.password` | its keystore password |
| `android.signing.key_password` | the key's own password, when it differs |
| `android.play.service_account` | the Play service account's JSON key |

Commands decrypt what they need **in memory, when they need it**. A file a
tool must read (a keystore for Gradle, a key for `xcodebuild`) is written
to a temporary file only you can read, and removed after. Secrets are
masked on screen and in the logs.

**How it's protected:** post-quantum, through
[ella.to/crypto](https://pkg.go.dev/ella.to/crypto) and Go's standard
library, at the strongest level each standard defines:

| | |
| --- | --- |
| Encryption | each save pads the secrets to a power of two and encrypts them to a fresh **ML-KEM-1024** key (FIPS 203), with HKDF-SHA-512 and **AES-256-GCM** |
| Signature | **ML-DSA-87** (FIPS 204) over the whole file; `vault.fingerprint` in the config pins the key, so a changed or swapped vault is refused before anything is decrypted |
| The key | one random 256-bit root, sealed under your passphrase stretched with **Argon2id** (64 MiB, 3 passes) |

A vault made by an older Relix (`relix-vault-1`: ML-KEM-768, ML-DSA-65)
still opens; `relix vault upgrade` moves it to the current format and pins
its new key. `relix doctor` says when one needs it.

**The passphrase** is the one thing to keep: put it in your password
manager. Without it the vault is useless, and Relix can't recover it. It is
read from, in order:

| | |
| --- | --- |
| `--key` | stdin's first line |
| `--key-file F` / `RELIX_KEY_FILE` | a file only its owner can read |
| `RELIX_PASSPHRASE` | the environment (CI) |
| nothing | a prompt, without echo |

```sh
security find-generic-password -w -s relix-myapp | relix release ios --key   # macOS Keychain
op read "op://Private/relix myapp/password" | relix release android --key   # 1Password
```

With `--key`, stdin is spent: answer questions with flags (`-y`).

## Versions

| | Example | Used as |
| --- | --- | --- |
| version | `2026.12.4-1a2b3` | the commit's day and hash: Android's versionName |
| store version | `2026.12.4` | the same without the hash: the App Store's version |
| build | `412` | the commit count + `version.build_offset`: both stores' build number |

Commit before each release: both stores refuse a build number they've
seen. A second App Store *release* on the same day needs
`RELIX_STORE_VERSION=2026.12.5`; `RELIX_BUILD` overrides the build.

- **iOS** gets `MARKETING_VERSION` and `CURRENT_PROJECT_VERSION` as build
  settings: Info.plist must use them (Xcode's default). Or set
  `ios.version_file` to an `.xcconfig`.
- **Android** gets the Gradle properties `relix.versionName` and
  `relix.versionCode`:

  ```groovy
  defaultConfig {
      versionCode((project.findProperty('relix.versionCode') ?: '1') as Integer)
      versionName(project.findProperty('relix.versionName') ?: 'dev')
  }
  ```

- **Hooks** get `RELIX_VERSION`, `RELIX_STORE_VERSION`, `RELIX_BUILD`,
  `RELIX_PLATFORM`: e.g. `make ios BUILD=$RELIX_BUILD` to build a Go
  library with gomobile first.

## Signing

- **iOS:** automatic. Xcode makes and renews the distribution certificate
  and profile through the API key (`-allowProvisioningUpdates`); nothing
  in Keychain, nothing on the developer site. The key needs **Admin**.
- **Android:** the bundle is signed with your upload key through Android
  Studio's own properties, passwords in the environment, never on a
  command line. `build.gradle` needs no signing code. Play re-signs the
  app with its own key (Play App Signing).
- **macOS:** Relix doesn't build Mac apps; the guide's
  [macOS section](docs/guide.md#macos-signing-and-notarizing) signs one
  by hand, with the same API key.

## CI

`--ci` (on by itself when the runner sets `CI`) logs for a log nobody
watches live: plain text, every action and API call as it starts and
ends, every tool's full output, steps folded into groups on GitHub
Actions, and no questions (pass `-y`).

Give it the secrets one of two ways, with the config committed without any:

- **The vault:** store `.relix/vault` as a secret file, restore it before
  the run, and set `RELIX_PASSPHRASE`.
- **Variables**, which win over the vault:

| Variable | Instead of |
| --- | --- |
| `RELIX_ASC_KEY` | the `.p8` key's contents |
| `RELIX_ASC_KEY_ID`, `RELIX_ASC_ISSUER_ID` | `ios.api.key_id`, `issuer_id` |
| `RELIX_KEYSTORE_BASE64` | the upload key: `base64 < upload.jks` |
| `RELIX_KEYSTORE_PASSWORD`, `RELIX_KEY_PASSWORD` | `android.signing.*` passwords |
| `RELIX_PLAY_SERVICE_ACCOUNT` | the service account JSON |
| `RELIX_PLAY_TRACK` | `android.track` |
| `RELIX_CONFIG` | where the config is |

```yaml
# GitHub Actions
- run: relix release android --track internal
  env:
    RELIX_PASSPHRASE: ${{ secrets.RELIX_PASSPHRASE }}
```

iOS needs a macOS runner with Xcode.

## Files

```
my-app/
├── .relix/                   git-ignored
│   ├── config.toml           the settings
│   ├── vault                 the secrets, encrypted and signed
│   ├── logs/                 every run, and every command's full output
│   └── build/                archives, bundles, reports
└── store/                    committed: reviewed like code
    ├── ios/
    │   ├── iphone-6.9/*.png  1320×2868, required
    │   ├── iphone-6.5/*.png  1284×2778
    │   ├── iphone-6.3/*.png  1206×2622
    │   ├── ipad-13/*.png     2064×2752, for iPad apps
    │   ├── header.png        3840×1646, search-results.png (3:2): for iOS 27
    │   └── listing/en-US/    description.txt, keywords.txt, support-url.txt, ...
    └── android/
        ├── listing/en-US/title.txt, short-description.txt, full-description.txt
        ├── icon-512.png, feature-graphic.png (1024×500)
        ├── phone/*.png       2 to 8
        ├── tablet-7/, tablet-10/
        └── data-safety.csv   the Data safety form: the Play Console's CSV, answered
```

Any PNG will do: Relix sends 8-bit RGB without alpha, as Play requires,
and leaves a set alone when the store already has the same pictures.

## Developing Relix

```sh
go test ./...
go build -o relix . && ./relix doctor
```

[AGENTS.md](AGENTS.md) maps the code.
