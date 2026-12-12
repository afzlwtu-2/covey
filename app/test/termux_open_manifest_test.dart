/// Checks that the manifest registers termux-app's TermuxOpenReceiver and its com.termux.files provider, which termux-tools' termux-open and xdg-open call by name.
library;

import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

void main() {
  final manifest = File('android/app/src/main/AndroidManifest.xml')
      .readAsStringSync();

  test('termux-open reaches com.termux/com.termux.app.TermuxOpenReceiver', () {
    expect(
      manifest,
      contains(
        '<receiver android:name="com.termux.app.TermuxOpenReceiver" '
        'android:exported="false" />',
      ),
    );
    expect(
      File('android/app/src/main/kotlin/com/termux/app/TermuxOpenReceiver.kt')
          .readAsStringSync(),
      contains('package com.termux.app'),
    );
  });

  test('one private provider serves com.termux.files with read grants', () {
    final provider = RegExp(
      r'<provider android:name="com\.termux\.app\.TermuxOpenReceiver\$ContentProvider"\s+'
      r'android:authorities="\$\{applicationId\}\.files" android:exported="false" '
      r'android:grantUriPermissions="true" />',
    );
    expect(provider.hasMatch(manifest), isTrue);
    expect(
      RegExp(r'authorities="\$\{applicationId\}\.files"')
          .allMatches(manifest)
          .length,
      1,
    );
    expect(manifest, isNot(contains('androidx.core.content.FileProvider')));
  });
}
