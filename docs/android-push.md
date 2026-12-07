# Android push notifications (FCM)

The Flutter app in `mobile/` can receive the notifications the server already
sends through Gotify. Delivery uses Firebase Cloud Messaging (HTTP v1), and the
Firebase configuration is handed to the app **at runtime** from the server, so
the APK is built without a `google-services.json` file or the Google Services
Gradle plugin.

Everything is configured in the web admin UI, not in environment variables:
*Settings → Integrations → Push*.

## 1. Create the Firebase project

1. Open the [Firebase console](https://console.firebase.google.com/) and create
   (or reuse) a project. Note the **project ID** (e.g. `traces-prod`).
2. Add an **Android app** to the project with the package name
   `xyz.vandijke.traces`. It must match `applicationId` in
   `mobile/android/app/build.gradle.kts`; a mismatch makes token registration
   fail with `INVALID_ARGUMENT`.
3. Open *Project settings → General* and copy the **Web API key**, the
   **Android app ID** (`1:…:android:…`) and the **messaging sender ID**. These
   four values become the app's `FirebaseOptions`; they are not secret.
4. Open *Project settings → Service accounts* and click **Generate new private
   key**. The downloaded JSON is the server credential used for HTTP v1 sends.
   Keep it secret: it can push to every device in the project.

## 2. Configure the server

In the web interface open **Settings → Integrations → Push** and fill in:

| Field | Meaning |
|---|---|
| Enable push notifications | Master switch. Saves are rejected while it is on if a field is missing or the service account cannot be parsed. |
| Firebase project ID | `traces-prod` — must match the service account. |
| Messaging sender ID | From *Project settings → General*. |
| Android app ID | `1:…:android:…` for `xyz.vandijke.traces`. |
| API key | The Web API key; delivered to the app as `FirebaseOptions.apiKey`. |
| Service account JSON | The whole downloaded JSON file, pasted as-is. Stored server-side and never returned in clear (the admin form shows `••••` once set). |

Saving drops the cached FCM sender, so the next notification signs a fresh
OAuth token with the new key. There is no restart step.

The app polls `GET /api/push/config` after sign-in and starts Firebase only when
the server answers with `enabled: true` and a complete set of options. A server
without push therefore costs the app one request and nothing else.

## 3. Enable notifications in the app

1. Sign in, open **Settings → Notifications** and turn on **Push notifications**.
2. Accept the Android 13+ permission prompt. The app registers its FCM token
   with `POST /api/push/devices` and stores the choice locally, so the next
   launch restores the registration without prompting again.
3. A token refresh (`onTokenRefresh`) re-registers silently. Signing out — or
   deleting the account — removes the token with
   `DELETE /api/push/devices` before the session is dropped.

## 4. Test delivery

From the admin UI press **Send test** in the Push card. The server sends
"TRACES test" to every registered device and reports how many succeeded, how
many failed and how many stale tokens were pruned. To test without the admin UI,
use *Firebase console → Messaging → Send test message* with the device token
found in the app's `getToken()` log line, or simply perform any action that
currently produces a Gotify notification (creating an event, uploading media,
a capsule reveal, …): push fans out to the same events.

## 5. Behaviour notes

- **One message per device.** Sends are sequential and never retried; a failure
  is logged. A token FCM reports as `UNREGISTERED`/`NOT_FOUND` is deleted from
  `push_devices` so it is not tried again.
- **No per-user targeting yet.** Every registered device receives every
  notification, exactly like the single Gotify channel. Tokens are stored with
  the owning user id, so per-user filtering is a small follow-up.
- **Foreground display is an in-app SnackBar.** Android draws the tray
  notification only while the app is in the background or terminated; a
  foreground message is surfaced in the app instead.
- **Android only.** The iOS project builds and runs unchanged but receives
  nothing: `FirebaseOptions` for iOS (`iosBundleId`, APNs) are not configured.
- **Cleartext servers.** A self-hosted HTTP server works because the app allows
  cleartext traffic; FCM itself always talks to Google over HTTPS.
- **Stored in clear.** The service account sits in the `push_settings` table
  like the Gotify token and SMTP password; the repo has no encryption-at-rest
  pattern for integration secrets. Protect the database file and backups.
