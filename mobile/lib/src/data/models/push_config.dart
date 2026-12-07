import 'json_utils.dart';

/// The server's answer to `GET /api/push/config`.
///
/// The Firebase client options are handed over at runtime instead of being
/// baked into the build, so the app ships without a google-services.json.
class PushConfig {
  const PushConfig({
    required this.enabled,
    this.apiKey = '',
    this.appId = '',
    this.messagingSenderId = '',
    this.projectId = '',
  });

  /// The server's master switch for push delivery.
  final bool enabled;

  final String apiKey;
  final String appId;
  final String messagingSenderId;
  final String projectId;

  /// Push can only start when the server has it switched on and supplied every
  /// field Firebase needs; a half-filled answer is treated as absent.
  bool get usable =>
      enabled &&
      apiKey.isNotEmpty &&
      appId.isNotEmpty &&
      messagingSenderId.isNotEmpty &&
      projectId.isNotEmpty;

  factory PushConfig.fromJson(Map<String, dynamic> json) {
    final firebase = asMap(json['firebase']);
    return PushConfig(
      enabled: asBool(json['enabled']),
      apiKey: asString(firebase['api_key']).trim(),
      appId: asString(firebase['app_id']).trim(),
      messagingSenderId: asString(firebase['messaging_sender_id']).trim(),
      projectId: asString(firebase['project_id']).trim(),
    );
  }
}
