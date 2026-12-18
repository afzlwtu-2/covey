// Checks that error text shown to the owner drops exception types and the core's JSON wrapper.
import 'package:covey/core/ui_helpers.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('plainError keeps only the message', () {
    expect(
      plainError(PlatformException(code: 'error', message: 'disk full')),
      'disk full',
    );
    expect(
      plainError(
        PlatformException(
          code: 'error',
          message: '{"code":"busy","message":"a chat is \\"running\\""}',
        ),
      ),
      'a chat is "running"',
    );
    expect(plainError(StateError('vault is locked')), 'vault is locked');
    expect(plainError(Exception('no route')), 'no route');
    expect(plainError('plain text'), 'plain text');
    expect(plainError(Exception('')), 'unknown error');
  });
}
