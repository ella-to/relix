# Getting through store review

What shipping hokm.online to the App Store and Google Play taught, as a
checklist. Most rejections had nothing to do with the code that was being
written; each item below cost days.

## Before the first submission

**Test release builds on real devices.** An emulator hides crashes. The
first Android builds of hokm.online crashed at launch, drew a black screen,
had no `INTERNET` permission and couldn't save a sign-in, on every real
phone, and passed on the emulator. Every one was a rejection, and repeated
rejections got the app *suspended*. With no Android phone, use Firebase
Test Lab (free: a few real devices a day):

```sh
gcloud firebase test android models list --filter=form=PHYSICAL
gcloud firebase test android run --type robo --app app-debug.apk \
  --device model=<MODEL>,version=<API> --timeout 5m
```

A game drawn in OpenGL can't be typed into by Robo, but it proves the app
starts, draws and doesn't crash. Check the screenshots. Once an app is
live, Play's pre-launch report does this on every upload. For iOS,
TestFlight on a real iPhone before every submission.

**A way in for the reviewer.** If the app signs in (email codes, magic
links, OTP), reviewers need an account that works without your inbox:
give it a fixed code on the server, keep it on while any review is pending,
and put it in App Store Connect (App Review Information) and Play Console
(App content → App access) with exact steps. A reviewer stuck at sign-in is
a rejection on its own.

**Account deletion.** Apple (5.1.1(v)) wants deletion *inside* the app for
any app that makes accounts; Google wants that and a web page where
deletion can be asked for without the app. Make the review account
undeletable so a reviewer can't lock the review out.

**Payments.** Digital goods sold in an app go through the store: In-App
Purchase on iOS, Play Billing on Android.
- Don't tell players, even in words, that something is sold on your
  website. Google refused hokm.online's Android app for "Hokm Pro is sold
  on hokm.online", and Apple can too. Outside the few programmes that allow
  it (US link-outs on iOS, Play's alternative billing in some regions),
  the app may not point elsewhere.
- In-App Purchase product IDs can never be renamed. The app must ask
  StoreKit for exactly the IDs App Store Connect has; a typo means "can't
  be bought", which App Review rejects (2.1).
- A first subscription must be submitted *with* an app version (add it in
  the version's In-App Purchases section), or the reviewer can't buy it.
- Simplest of all: ship free first, sell later. Keep the selling code
  behind a server switch so it can come back without a new review of the
  whole app.

**Privacy answers must match the app and the policy.** If the app mails
players news or offers, say so in the privacy policy, in App Privacy
(*Developer's Advertising or Marketing*) and in Play's Data safety
(*Developer communications*), and give every such mail a one-click
unsubscribe (`List-Unsubscribe`, RFC 8058). A policy that says "we send no
marketing" while the app does is a mismatch reviewers look for.

**Store pages from your website.** Don't send phones from your site to a
store page before the app is live there: until then it answers 404.

## Screenshots and listing

- PNG or JPEG, **8-bit RGB, no alpha**. Design tools and ImageMagick often
  write 16-bit PNGs, which Play refuses. Relix re-encodes every image.
- The App Store needs the 6.9" iPhone set (1320×2868); others scale from
  it. iPad apps need 13" (2064×2752) too.
- Screenshots go to a *localization* of the version: the app's primary
  language, which may be `en-CA` or `en-GB`, not `en-US`. Relix uses the
  primary one unless `ios.locale` says otherwise.
- A version's screenshots, build and text are locked while it waits for or
  is in review. Remove it from review to change them.
- Keep the listing in the repository (`store/android/listing/`) so it is
  reviewed like code, and so the description says what the app does now
  (free, or what it costs, consistently with the app).

## A review that waits

Most App Store reviews take a day or two. If `relix ios status` shows a
submission waiting more than a week:

1. Look for a question: App Store Connect → the app → App Review messages,
   and the Account Holder's email. Check Business → Agreements: an
   agreement waiting to be accepted holds things up.
2. If the build in review is old, or wouldn't pass anyway, take it out:
   the version → **Remove from Review**, attach a new build (`relix ios
   submit` does it, renaming the version to the build's number if they
   differ), and submit again. After a long wait there's no place in the
   queue to lose.
3. Ask for an expedited review (https://developer.apple.com/contact/app-store/
   → App Review → request an expedited review), with a reason: a launch
   date, a holiday, a critical fix. Apple grants a few a year.
4. App Review slows around 23–27 December. Submit early in December.

## Google Play: suspended

"Violation of Enforcement Process policy: repeated app rejections" suspends
the app (and warns the account). `relix doctor` and `relix android report`
say so (`403: The app is suspended`); nothing can be uploaded until an
appeal succeeds.

- **Never** publish the same app under a new package name or from another
  account: Google treats it as evading the suspension and terminates the
  account and every account linked to it.
- Read every earlier rejection: Play Console → Inbox, and Policy status.
- Fix everything first: the app, the review account, Data safety, content
  rating, target audience, ads, deletion URL. Test on real devices and keep
  the links.
- Appeal once, from Policy status → the suspension → **Appeal**, choosing
  "I understand what led to this issue and will fix it". The box holds
  1,000 characters: admit what went wrong in a sentence or two, then list
  what you will do. For example:

  > Earlier builds were rightly rejected: builds sent on 14–16 Nov crashed
  > at launch and could not sign in on real devices; I had tested only on
  > an emulator. All defects are fixed. One build also told players a
  > subscription was sold on our website, which breaks the Payments policy.
  >
  > If reinstated, I will: 1. ship the app free, with no purchases and no
  > mention of any other way to pay; 2. test every build on real devices
  > (Firebase Test Lab) and with the pre-launch report before review;
  > 3. keep App access current (review account and code); 4. keep Data
  > safety, content rating and account deletion accurate; 5. check each
  > release against the Developer Program Policies first.

- Answers take up to 7 days, sometimes more. Don't upload in the meantime.
- Once reinstated: `relix android release --track production --listing`.

## Every release

```sh
git commit ...                     # the build number is the commit count
relix doctor                       # settings, keys, both stores, the assets
relix ios release --screenshots --submit
relix android release --track production --listing
relix ios status                   # a day or two later
relix android report               # crashes and ANRs in the first days
```
