# Starting an app: iOS, Android, macOS

From nothing to a first build in each store's testing track. Do it once per
app; after that, `relix release ios` and `relix release android` do every
release.

| | Costs | Takes |
| --- | --- | --- |
| [iOS](#ios) | $99 a year | ~30 min, plus Apple's enrolment (a day or two) |
| [Android](#android) | $25 once | ~45 min, plus Google's identity check (days); new personal accounts test for 14 days first |
| [macOS](#macos-signing-and-notarizing) | the same Apple membership | ~20 min |

Before any of it, `relix run ios` and `relix run android` run the app on
a simulator or emulator: no account needed. Run `relix doctor` after each step: it says what's still missing, and links
the page to fix it on.

---

## iOS

### 1. The developer account

Enrol in the [Apple Developer Program](https://developer.apple.com/programs/enroll/).
An organisation needs a D-U-N-S number; an individual only an Apple ID.

### 2. The Xcode project

In the app target:

- **Signing & Capabilities:** *Automatically manage signing* on, your
  team, the **bundle ID** (`com.example.myapp`). It can never change once
  the app ships.
- **Info.plist** versions: `$(MARKETING_VERSION)` and
  `$(CURRENT_PROJECT_VERSION)` (Xcode's default).
- **Product › Scheme › Manage Schemes:** tick *Shared* on the app's scheme.

### 3. The API key

[App Store Connect › Users and Access › Integrations](https://appstoreconnect.apple.com/access/integrations/api):

1. The Account Holder presses **Request Access**, once.
2. **Team Keys › +**, access **Admin** (Xcode makes certificates with it).
3. Note the **Issuer ID** (above the list) and the **Key ID**.
4. **Download** `AuthKey_<KEY ID>.p8`. It downloads **once**: put it in
   `.relix/` now.

### 4. The app record

Apple's API can't create apps. [Apps](https://appstoreconnect.apple.com/apps)
› **+ › New App**: iOS, the name, the language, the bundle ID (Relix
registers it on the first release if it isn't listed yet; or
[register it](https://developer.apple.com/account/resources/identifiers/add/bundleId)
now), any SKU.

### 5. Relix

```sh
relix init          # finds the project, scheme, team; asks for the key
relix vault init --remove-plaintext
relix doctor
relix run ios       # try it on a simulator first
relix release ios   # build, sign, upload, TestFlight
```

### 6. Only in App Store Connect

Once per app, before the first review: description, keywords, support
and privacy policy URLs, age rating, **App Privacy**, price, and a sign-in
for App Review if the app has accounts. For external testers: TestFlight
› Test Information. See [store-review.md](store-review.md) for what gets
apps rejected.

---

## Android

### 1. The Play Console account

[Sign up](https://play.google.com/console/signup) and verify your identity
(it can take days). A new **personal** account must run a closed test with
**12 testers for 14 days** before production opens (`--track alpha`);
organisation accounts are exempt.

### 2. The Gradle project

In `app/build.gradle`: the `applicationId` (it can never change once the
app ships), and the version from Relix:

```groovy
defaultConfig {
    applicationId "com.example.myapp"
    versionCode((project.findProperty('relix.versionCode') ?: '1') as Integer)
    versionName(project.findProperty('relix.versionName') ?: 'dev')
}
```

No `signingConfig` for release: Relix signs. Install
[Android Studio](https://developer.android.com/studio) and open the
project once, for the SDK and a JDK.

### 3. The upload key

```sh
relix init
relix keystore android    # makes .relix/upload.jks and its password
```

Play re-signs your app with its own key; this one only proves uploads are
yours. Lost, it can be reset through Play support, which takes days:
`relix vault init` keeps it safe.

### 4. The app

[Play Console](https://play.google.com/console) › **Create app**. Keep
**Play App Signing** on.

### 5. The first bundle, by hand

Google requires it:

```sh
relix build android
```

Then **Testing › Internal testing › Create new release**, upload the
`.aab` it printed, and roll it out.

### 6. The service account

So Relix can upload without you:

1. [Enable the Google Play Android Developer API](https://console.cloud.google.com/apis/library/androidpublisher.googleapis.com)
   in a Google Cloud project (and the
   [Reporting API](https://console.cloud.google.com/apis/library/playdeveloperreporting.googleapis.com),
   for `relix status android`).
2. [Service accounts](https://console.cloud.google.com/iam-admin/serviceaccounts)
   › **Create** (no roles) › **Keys › Add key › JSON** › save it as
   `.relix/play-service-account.json`.
3. [Users and permissions](https://play.google.com/console/users-and-permissions)
   › **Invite new users** › its email › your app › *Release to production*,
   *Release apps to testing tracks*, *Manage store presence*, *View app
   information*.

Access can take up to a day to start working.

### 7. Relix

```sh
relix vault init --remove-plaintext
relix doctor
relix run android                       # try it on an emulator first
relix release android --track internal
```

### 8. Only in the Play Console

Data safety, content rating, app access (a review account if there's a
sign-in), target audience, ads, privacy policy, and the account deletion
URL.

---

## macOS: signing and notarizing

Relix doesn't build Mac apps, but they use the same Apple account and the
same API key. Pick where the app goes:

| | Mac App Store | Outside it (Developer ID) |
| --- | --- | --- |
| Certificate | Apple Distribution + Mac Installer Distribution | Developer ID Application |
| Required | App Sandbox | Hardened Runtime, then notarization |
| Made by | Xcode, automatically | the Account Holder (or an Admin given access), once |
| Users get it | from the App Store | a `.dmg` or `.zip` you host |

In the Mac target: *Automatically manage signing* on, and under Signing
& Capabilities, **Hardened Runtime** (both) and **App Sandbox** (App Store).

Take the API key out of the vault for the commands below, and remove it
after:

```sh
relix vault get ios.api.key --out /tmp/AuthKey.p8
AUTH="-allowProvisioningUpdates -authenticationKeyPath /tmp/AuthKey.p8 \
      -authenticationKeyID ABC123DEF4 -authenticationKeyIssuerID <ISSUER ID>"
```

### The Mac App Store

Add macOS to the app in [App Store Connect](https://appstoreconnect.apple.com/apps)
(or make a new app), then archive and upload:

```sh
xcodebuild archive -scheme MyMacApp -destination 'generic/platform=macOS' \
  -archivePath build/MyMacApp.xcarchive $AUTH
xcodebuild -exportArchive -archivePath build/MyMacApp.xcarchive \
  -exportOptionsPlist AppStore.plist -exportPath build $AUTH
```

`AppStore.plist`: `method` `app-store-connect`, `destination` `upload`,
`teamID` yours.

### Developer ID, outside the store

```sh
xcodebuild archive -scheme MyMacApp -destination 'generic/platform=macOS' \
  -archivePath build/MyMacApp.xcarchive $AUTH
xcodebuild -exportArchive -archivePath build/MyMacApp.xcarchive \
  -exportOptionsPlist DeveloperID.plist -exportPath build $AUTH

ditto -c -k --keepParent build/MyMacApp.app build/MyMacApp.zip
xcrun notarytool submit build/MyMacApp.zip --wait \
  --key /tmp/AuthKey.p8 --key-id ABC123DEF4 --issuer <ISSUER ID>
xcrun stapler staple build/MyMacApp.app
spctl -a -vv build/MyMacApp.app      # "accepted, source=Notarized Developer ID"
```

`DeveloperID.plist`: `method` `developer-id`, `teamID` yours,
`signingStyle` `automatic`.

Shipping a `.dmg`? Sign it too (`codesign -s "Developer ID Application:
<Team>" MyMacApp.dmg`), then notarize and staple the `.dmg` the same way.
When notarization fails, `xcrun notarytool log <id> ...` says why: usually
a binary without Hardened Runtime, or one signed by someone else.

```sh
rm /tmp/AuthKey.p8
```
