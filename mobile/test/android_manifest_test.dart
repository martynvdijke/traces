import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

void main() {
  final manifest = File('android/app/src/main/AndroidManifest.xml')
      .readAsStringSync();
  final gradle = File('android/app/build.gradle.kts').readAsStringSync();

  test('manifest grants INTERNET', () {
    expect(manifest, contains('android.permission.INTERNET'));
  });

  test('manifest allows saving camera photos to the gallery on API <= 29', () {
    expect(
      manifest,
      matches(
        RegExp(
          r'android:name="android\.permission\.WRITE_EXTERNAL_STORAGE"'
          r'\s+android:maxSdkVersion="29"',
        ),
      ),
      reason:
          'gal needs WRITE_EXTERNAL_STORAGE to save on Android 10 and older',
    );
  });

  test('release manifest blocks cleartext, debug permits local HTTP', () {
    expect(
      manifest,
      isNot(contains('android:usesCleartextTraffic="true"')),
      reason: 'the session cookie must never travel over cleartext in release',
    );
    final debugManifest = File('android/app/src/debug/AndroidManifest.xml')
        .readAsStringSync();
    expect(debugManifest, contains('android:usesCleartextTraffic="true"'));
  });

  test('manifest allows push notifications and names the tray channel', () {
    expect(
      manifest,
      contains('android.permission.POST_NOTIFICATIONS'),
      reason: 'Android 13+ refuses to post a notification without the grant',
    );
    expect(
      manifest,
      contains('com.google.firebase.messaging.default_notification_icon'),
    );
    expect(
      manifest,
      contains('com.google.firebase.messaging.default_notification_channel_id'),
    );
  });

  test('MainActivity pre-creates the traces_default notification channel', () {
    final activity = File(
      'android/app/src/main/kotlin/xyz/vandijke/traces/MainActivity.kt',
    ).readAsStringSync();
    expect(activity, contains('NotificationChannel'));
    expect(activity, contains('"traces_default"'));
    expect(activity, contains('IMPORTANCE_HIGH'));
    expect(activity, contains('Build.VERSION_CODES.O'));
    expect(manifest, contains('android:value="traces_default"'));
  });

  test('manifest keeps the session out of Android backups', () {
    expect(manifest, contains('android:allowBackup="false"'));
    expect(manifest, contains('android:fullBackupContent="false"'));
    expect(
      manifest,
      contains('android:dataExtractionRules="@xml/data_extraction_rules"'),
    );

    final rules = File(
      'android/app/src/main/res/xml/data_extraction_rules.xml',
    );
    expect(rules.existsSync(), isTrue);
    final xml = rules.readAsStringSync();
    expect(xml, contains('<cloud-backup>'));
    expect(xml, contains('<device-transfer>'));
    for (final domain in [
      'root',
      'file',
      'database',
      'sharedpref',
      'external',
    ]) {
      expect(
        RegExp('<exclude domain="$domain" path="\\." ?/>')
            .allMatches(xml)
            .length,
        2,
        reason: 'domain $domain must be excluded from both backup paths',
      );
    }
  });

  test('manifest registers the traces://auth OIDC callback activity', () {
    expect(
      manifest,
      contains('com.linusu.flutter_web_auth_2.CallbackActivity'),
    );
    expect(manifest, contains('android:scheme="traces"'));
    expect(manifest, contains('android:host="auth"'));
    expect(manifest, contains('android:exported="true"'));
    expect(manifest, contains('android:taskAffinity=""'));
  });

  test('release build wires key.properties signing with a debug fallback', () {
    expect(gradle, contains('key.properties'));
    expect(gradle, contains('releaseSigningConfig'));
    expect(gradle, contains('signingConfigs.getByName("debug")'));
  });

  test('launcher activity source is committed and correctly packaged', () {
    final activity = RegExp(r'android:name="\.([A-Za-z0-9_]+)"')
        .firstMatch(manifest)
        ?.group(1);
    expect(
      activity,
      isNotNull,
      reason: 'AndroidManifest must declare a launcher activity',
    );

    final namespace = RegExp(r'namespace\s*=\s*"([^"]+)"')
        .firstMatch(gradle)
        ?.group(1);
    expect(
      namespace,
      isNotNull,
      reason: 'build.gradle.kts must set a namespace',
    );

    final source = File(
      'android/app/src/main/kotlin/${namespace!.replaceAll('.', '/')}/$activity.kt',
    );
    expect(
      source.existsSync(),
      isTrue,
      reason:
          'The launcher Activity source must be committed; a missing '
          '$activity.kt builds fine but crashes on launch with '
          'ActivityNotFoundException (an unanchored "traces" entry in the root '
          '.gitignore used to hide it from git).',
    );
    expect(source.readAsStringSync(), contains('class $activity'));
  });
}
