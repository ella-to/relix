package config

// Help is where a setting's value is found or made: what to do, and the
// page to do it on. The settings tables show it for a missing or wrong
// value; the template and the README carry the same links.
type Help struct {
	Text string
	URL  string
}

// The pages the settings come from.
const (
	URLAppleAccount  = "https://developer.apple.com/account"
	URLIdentifiers   = "https://developer.apple.com/account/resources/identifiers/list"
	URLASCKeys       = "https://appstoreconnect.apple.com/access/integrations/api"
	URLASCApps       = "https://appstoreconnect.apple.com/apps"
	URLXcode         = "https://apps.apple.com/app/xcode/id497799835"
	URLAndroidStudio = "https://developer.android.com/studio"
	URLApplicationID = "https://developer.android.com/build/configure-app-module#set-application-id"
	URLUploadKey     = "https://developer.android.com/studio/publish/app-signing#generate-key"
	URLPlayConsole   = "https://play.google.com/console"
	URLPlayUsers     = "https://play.google.com/console/users-and-permissions"
	URLPlayTracks    = "https://support.google.com/googleplay/android-developer/answer/9845334"
	URLPlayLanguages = "https://support.google.com/googleplay/android-developer/answer/9844778"
	URLServiceAccts  = "https://console.cloud.google.com/iam-admin/serviceaccounts"
	URLPublisherAPI  = "https://console.cloud.google.com/apis/library/androidpublisher.googleapis.com"
	URLReportingAPI  = "https://console.cloud.google.com/apis/library/playdeveloperreporting.googleapis.com"
	URLReleaseStatus = "https://developers.google.com/android-publisher/api-ref/rest/v3/edits.tracks#status"
	URLGit           = "https://git-scm.com/downloads"
)

var helps = map[string]Help{
	"app.name":              {"the app's name, as the stores show it", ""},
	"platforms":             {"set ios.enabled or android.enabled to true", ""},
	"ios.bundle_id":         {"the app's bundle ID: Xcode > the target > Signing & Capabilities", URLIdentifiers},
	"ios.team_id":           {"Account > Membership details > Team ID (10 characters)", URLAppleAccount},
	"ios.project":           {"the .xcodeproj, or ios.workspace for an .xcworkspace (CocoaPods)", ""},
	"ios.scheme":            {"a shared scheme: Xcode > Product > Scheme > Manage Schemes > Shared", ""},
	"ios.api.key_id":        {"Users and Access > Integrations > Team Keys: the key's Key ID", URLASCKeys},
	"ios.api.issuer_id":     {"Users and Access > Integrations: the Issuer ID above the keys", URLASCKeys},
	"ios.api.key_file":      {"Team Keys > + (access Admin) > download AuthKey_<KEY ID>.p8: it downloads once", URLASCKeys},
	"ios.testflight_groups": {"the app > TestFlight: the groups' names", URLASCApps},

	"android.package":              {"applicationId in app/build.gradle", URLApplicationID},
	"android.project":              {"the Gradle project: the folder with gradlew", ""},
	"android.signing.keystore":     {"`relix android keystore` makes one", URLUploadKey},
	"android.signing.alias":        {"the key's alias in the keystore (keytool -list)", URLUploadKey},
	"android.signing.password":     {"the keystore's password: `relix vault set android.signing.password`", URLUploadKey},
	"android.play.service_account": {"Google Cloud > Service accounts > Keys > Add key > JSON; then invite its email in Play Console > Users and permissions", URLServiceAccts},
	"android.track":                {"internal, alpha (closed), beta (open), production, or a closed track's name", URLPlayTracks},
	"android.release_status":       {"completed, draft, inProgress (a staged rollout) or halted", URLReleaseStatus},
	"android.language":             {"the listing's language, as Play names it: en-US, fr-FR, ...", URLPlayLanguages},
	"android.contact_email":        {"a support address, shown on the listing", ""},
	"android.signing.key_password": {"the key's own password, when it differs from the keystore's", URLUploadKey},
	"version.build_offset":         {"added to the commit count; `relix doctor` says by how much when the stores are ahead", ""},
	"vault.fingerprint":            {"`relix vault verify` prints it", ""},
	"hooks.before_ios":             {"a shell command run before the Xcode build", ""},
	"hooks.before_android":         {"a shell command run before the Gradle build", ""},
	"ios.workspace":                {"the .xcworkspace, for CocoaPods projects", ""},
	"android.module":               {"the app module in the Gradle project", ""},
}

// HelpFor is the help for the setting key, empty when there is none.
func HelpFor(key string) Help { return helps[key] }
