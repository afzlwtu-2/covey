// The wide sidebar's limits list shows every sign-in's windows with what is left and when each resets, in 5-hour, weekly, monthly order, and a Sign in button for a signed-out account instead of its error.
import 'dart:async';

import 'package:covey/features/chat/agent_tiles.dart'
    show knownModelsForTarget, mergeKnownModels;
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_controls.dart';
import 'package:covey/features/chat/chat_limits_panel.dart';
import 'package:covey/features/chat/chat_new.dart';
import 'package:covey/features/chat/folder_chat_tile.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _FakeNewChatClient extends ChatClient {
  _FakeNewChatClient({required this.overviewBody, required this.quotaFuture})
    : super('/nonexistent.sock');

  final Map<String, dynamic> overviewBody;
  final Future<Map<String, dynamic>> quotaFuture;
  int quotaCalls = 0;
  final List<Object?> creates = [];

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Map<String, String>? query,
    Object? body,
    Duration timeout = const Duration(seconds: 30),
  }) async {
    if (path == '') return overviewBody;
    if (path == '/quota') {
      quotaCalls++;
      return quotaFuture;
    }
    if (method == 'POST' && path == '/sessions') {
      creates.add(body);
      return {'id': 'c-new', 'title': 'New chat'};
    }
    if (path == '/hub/store') {
      return {
        'status': {'exists': false},
      };
    }
    return const {};
  }
}

Future<void> _chooseCustomModel(
  WidgetTester tester,
  String signin,
  String id,
) async {
  final chip = find.byKey(ValueKey('new-chat-model-$signin'));
  await tester.ensureVisible(chip);
  await tester.tap(chip);
  await tester.pumpAndSettle();
  await tester.enterText(find.byKey(const ValueKey('model-custom')), id);
  await tester.pumpAndSettle();
  await tester.tap(find.byKey(const ValueKey('model-use')));
  await tester.pumpAndSettle();
}

void main() {
  test('short window names', () {
    expect(limitShortName('5h'), '5h');
    expect(limitShortName('week'), 'Week');
    expect(limitShortName('month'), 'Month');
    expect(limitShortName('5h · Gemini'), '5h Gemini');
    expect(limitShortName('week · other models'), 'Week other');
  });

  testWidgets(
    'every sign-in, its windows and resets; Sign in when signed out',
    (tester) async {
      final now = DateTime.now();
      int at(Duration d) => now.add(d).millisecondsSinceEpoch ~/ 1000;
      Map? signIn;
      var open = true;
      late StateSetter set;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SizedBox(
              width: 290,
              child: StatefulBuilder(
                builder: (context, s) {
                  set = s;
                  return AccountLimitsPanel(
                    open: open,
                    onToggle: () => set(() => open = !open),
                    highlight: 'codex/osama',
                    onSignIn: (q) => signIn = q,
                    quotas: [
                      {
                        'provider': 'claude',
                        'name': 'Claude Code',
                        'error':
                            'this Claude sign-in does not report usage limits',
                      },
                      {
                        'provider': 'codex',
                        'name': 'Codex',
                        'signin': true,
                        'error': 'failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 401 Unauthorized',
                      },
                      {
                        'provider': 'codex',
                        'account': 'osama',
                        'plan': 'plus',
                        'limits': [
                          {
                            'window': 'week',
                            'used_percent': 39,
                            'resets_at': at(
                              const Duration(days: 3, hours: 4, minutes: 30),
                            ),
                          },
                          {
                            'window': '5h',
                            'used_percent': 38,
                            'resets_at': at(
                              const Duration(hours: 2, minutes: 5, seconds: 30),
                            ),
                          },
                        ],
                      },
                      {
                        'provider': 'codex',
                        'account': 'afzlwtu',
                        'limits': [
                          {'window': 'month', 'used_percent': 95},
                        ],
                      },
                    ],
                  );
                },
              ),
            ),
          ),
        ),
      );
      // Windows in 5-hour, weekly order, with what is left and the reset.
      final five = tester.getTopLeft(find.text('5h')).dy;
      final week = tester.getTopLeft(find.text('Week')).dy;
      expect(five, lessThan(week));
      expect(find.text('62%'), findsOneWidget);
      expect(find.text('↻ 2h 05m'), findsOneWidget);
      expect(find.text('↻ 3d 4h'), findsOneWidget);
      expect(find.text('Month'), findsOneWidget);
      expect(find.text('5%'), findsOneWidget);
      // The signed-out account: a button, not the 401 text.
      expect(find.textContaining('401'), findsNothing);
      expect(find.text('Signed out'), findsOneWidget);
      await tester.tap(
        find.descendant(
          of: find.byKey(const ValueKey('sidebar-signin-codex-')),
          matching: find.text('Sign in'),
        ),
      );
      expect(signIn?['provider'], 'codex');
      // A sign-in without a readout says so briefly.
      expect(find.text('no readout'), findsOneWidget);
      expect(find.textContaining('does not report'), findsNothing);
      // Folded: one line with the lowest window and the signed-out count.
      await tester.tap(find.byKey(const ValueKey('sidebar-limits-toggle')));
      await tester.pump();
      expect(find.text('5h'), findsNothing);
      expect(
        find.textContaining(
          'lowest 5% left · 1 signed out',
          findRichText: true,
        ),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'always shows open chat limits by default, groups profiles into workspaces, and filters by group',
    (tester) async {
      final now = DateTime.now();
      int at(Duration d) => now.add(d).millisecondsSinceEpoch ~/ 1000;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SizedBox(
              width: 300,
              child: AccountLimitsPanel(
                open: true,
                onToggle: () {},
                highlight: 'codex/osama',
                inUse: const {'claude/work'},
                onSignIn: (_) {},
                quotas: [
                  const {
                    'provider': 'codex',
                    'account': 'expired',
                    'signin': true,
                    'error': '401',
                  },
                  const {
                    'provider': 'claude',
                    'account': 'idle',
                    'plan': 'pro',
                    'limits': [
                      {'window': '5h', 'used_percent': 0},
                    ],
                  },
                  {
                    'provider': 'codex',
                    'account': 'osama',
                    'plan': 'plus',
                    'active': true,
                    'limits': [
                      {
                        'window': '5h',
                        'used_percent': 35,
                        'resets_at': at(const Duration(hours: 2)),
                      },
                      {'window': 'week', 'used_percent': 40},
                    ],
                  },
                  const {
                    'provider': 'claude',
                    'account': 'work',
                    'plan': 'pro',
                    'limits': [
                      {'window': '5h', 'used_percent': 20},
                    ],
                  },
                  const {
                    'provider': 'codex',
                    'account': 'poco-share',
                    'borrowed_from': 'POCO',
                    'hold_state': 'borrowed',
                    'limits': [
                      {'window': '5h', 'used_percent': 10},
                    ],
                  },
                ],
              ),
            ),
          ),
        ),
      );
      // Open chat's limits ALWAYS stay visible (highlighted, never hidden).
      expect(
        find.byKey(const ValueKey('sidebar-limit-codex-osama')),
        findsOneWidget,
      );
      // Profiles are grouped into Paid Profiles and Free Profiles (no Borrowed Profiles).
      expect(find.text('Paid Profiles · 3'), findsOneWidget);
      expect(find.text('Free Profiles · 2'), findsOneWidget);
      expect(find.text('Borrowed Profiles · 1'), findsNothing);
      // Inside Paid Profiles, active/in-use (osama/work) sit above untouched (idle).
      final workY = tester
          .getTopLeft(find.byKey(const ValueKey('sidebar-limit-claude-work')))
          .dy;
      final idleY = tester
          .getTopLeft(find.byKey(const ValueKey('sidebar-limit-claude-idle')))
          .dy;
      expect(workY, lessThan(idleY));
      // Filtering by Free Profiles shows only free profiles (including owned seats).
      final freeChip = find.byKey(const ValueKey('limits-group-Free Profiles'));
      await tester.ensureVisible(freeChip);
      await tester.pumpAndSettle();
      await tester.tap(freeChip);
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('sidebar-limit-codex-poco-share')),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey('sidebar-limit-codex-osama')),
        findsNothing,
      );
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets('a wide sidebar puts a sign-in and its windows on one line', (
    tester,
  ) async {
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: SizedBox(
            width: 510,
            child: AccountLimitsPanel(
              open: true,
              onToggle: () {},
              quotas: const [
                {
                  'provider': 'claude',
                  'account': 'hsaan',
                  'plan': 'pro',
                  'limits': [
                    {'window': '5h', 'used_percent': 0},
                    {'window': 'week', 'used_percent': 9},
                  ],
                },
              ],
            ),
          ),
        ),
      ),
    );
    final name = tester.getCenter(
      find.textContaining('hsaan', findRichText: true),
    );
    final five = tester.getCenter(find.text('5h'));
    final week = tester.getCenter(find.text('Week'));
    expect((five.dy - name.dy).abs(), lessThan(4));
    expect((week.dy - five.dy).abs(), lessThan(4));
    final row = tester.getSize(
      find.byKey(const ValueKey('sidebar-limit-claude-hsaan')),
    );
    expect(row.height, lessThan(30));
    expect(tester.takeException(), isNull);
  });

  testWidgets(
    'NewChatSheet fetches host quotas when initial quotas lack targets and avoids false "No usage limits reported" while loading',
    (tester) async {
      final quotaCompleter = Completer<Map<String, dynamic>>();
      final client = _FakeNewChatClient(
        overviewBody: {
          'home': '/home/afzl',
          'recent': ['/home/afzl/covey'],
          'providers': [
            {'id': 'claude', 'name': 'Claude Code', 'available': true},
            {'id': 'codex', 'name': 'Codex', 'available': true},
          ],
          'accounts': [
            {
              'provider': 'claude',
              'account': 'hsaan',
              'name': 'Claude Code · hsaan',
              'group': 'Paid Profiles',
            },
            {
              'provider': 'codex',
              'account': 'osama',
              'name': 'Codex · osama',
              'group': 'Paid Profiles',
            },
          ],
          'profile_groups': [
            'Paid Profiles',
            'Free Profiles',
            'Borrowed Profiles',
          ],
        },
        quotaFuture: quotaCompleter.future,
      );

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: NewChatSheet(
              cwd: '/home/afzl/covey',
              client: client,
              host: const ChatHost('laptop', 'probook-450-g9'),
              // Simulate stale/wrong-host quotas passed in: lacks laptop's named accounts!
              quotas: const [
                {'provider': 'claude', 'account': '', 'name': 'Claude Code'},
              ],
            ),
          ),
        ),
      );
      await tester.pump();
      await tester.pump();

      // Should have detected missing quotas for laptop's accounts and kicked off quotaRead.
      expect(client.quotaCalls, 1);
      // While quotaRead is in flight, tiles must show "Loading limits…" rather than "No usage limits reported".
      expect(find.text('Loading limits…'), findsNWidgets(2));
      expect(find.text('No usage limits reported'), findsNothing);

      // Once quotaRead resolves, real limits replace the loading text.
      quotaCompleter.complete({
        'profile_groups': [
          'Paid Profiles',
          'Free Profiles',
          'Borrowed Profiles',
        ],
        'quotas': [
          {
            'provider': 'claude',
            'account': 'hsaan',
            'plan': 'pro',
            'limits': [
              {'window': '5h', 'used_percent': 20},
            ],
          },
          {
            'provider': 'codex',
            'account': 'osama',
            'plan': 'plus',
            'limits': [
              {'window': 'week', 'used_percent': 35},
            ],
          },
        ],
      });
      await tester.pumpAndSettle();

      expect(find.text('Loading limits…'), findsNothing);
      expect(find.text('80%'), findsOneWidget);
      expect(find.text('65%'), findsOneWidget);
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets(
    'NewChatSheet auto-selects initial profile and explicit model; Shift+Enter adds newline and Enter starts',
    (tester) async {
      final client = _FakeNewChatClient(
        overviewBody: {
          'home': '/home/afzl',
          'recent': ['/home/afzl/covey'],
          'providers': [
            {'id': 'claude', 'name': 'Claude Code', 'available': true},
            {'id': 'codex', 'name': 'Codex', 'available': true},
          ],
          'accounts': [
            {
              'provider': 'claude',
              'account': 'hsaan',
              'name': 'Claude Code · hsaan',
              'group': 'Paid Profiles',
            },
          ],
          'quotas': [
            {
              'provider': 'claude',
              'account': 'hsaan',
              'plan': 'pro',
              'limits': [
                {'window': '5h', 'used_percent': 10},
              ],
            },
          ],
          'profile_groups': [
            'Paid Profiles',
            'Free Profiles',
            'Borrowed Profiles',
          ],
        },
        quotaFuture: Future.value(const {'quotas': []}),
      );

      OpenChat? opened;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: NewChatSheet(
              cwd: '/home/afzl/covey',
              client: client,
              host: const ChatHost(null, 'Laptop'),
              onOpen: (o) => opened = o,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // The sole usable profile is pre-selected automatically.
      expect(
        find.byKey(const ValueKey('new-chat-agent-claude-hsaan-badge')),
        findsOneWidget,
      );

      // Pick a custom model (no known_models in this mock), then test Shift+Enter (newline) and Enter (submit).
      await _chooseCustomModel(tester, 'claude-hsaan', 'sonnet');
      final promptFinder = find.byKey(const ValueKey('new-chat-prompt'));
      await tester.ensureVisible(promptFinder);
      await tester.tap(promptFinder);
      await tester.pump();
      await tester.enterText(promptFinder, 'First line');
      await tester.pump();

      await tester.sendKeyDownEvent(LogicalKeyboardKey.shiftLeft);
      await tester.sendKeyEvent(LogicalKeyboardKey.enter);
      await tester.sendKeyUpEvent(LogicalKeyboardKey.shiftLeft);
      await tester.pump();
      expect(client.creates, isEmpty);
      expect(
        tester.widget<TextField>(promptFinder).controller!.text,
        'First line\n',
      );

      await tester.sendKeyEvent(LogicalKeyboardKey.enter);
      await tester.pumpAndSettle();
      expect(client.creates, hasLength(1));
      expect(opened?.info['id'], 'c-new');
      expect(tester.takeException(), isNull);
    },
  );

  test('mergeKnownModels prefers primary, clears fallback choice, and matches provider family', () {
    final merged = mergeKnownModels(
      const {
        'claude/local': {
          'models': [
            {'id': 'opus', 'name': 'Opus'},
          ],
          'model': 'opus',
        },
      },
      const {
        'claude/local': {
          'models': [
            {'id': 'old', 'name': 'Old'},
          ],
          'model': 'old',
        },
        'claude-acp': {
          'models': [
            {
              'id': 'sonnet',
              'name': 'Sonnet',
              'efforts': ['low', 'high'],
            },
          ],
          'model': 'sonnet',
          'effort': 'high',
        },
      },
    );
    expect(merged['claude/local']['model'], 'opus');
    expect(merged['claude-acp']['model'], '');
    expect(merged['claude-acp']['effort'], '');

    final resolved = knownModelsForTarget(merged, const {
      'provider': 'claude',
      'account': 'borrower-abc',
    });
    expect((resolved['models'] as List).first['id'], 'opus');
    expect(resolved['model'], '');

    final familyResolved = knownModelsForTarget(
      {'claude-acp': merged['claude-acp']},
      const {'provider': 'claude', 'account': 'borrower-abc'},
    );
    expect((familyResolved['models'] as List).first['id'], 'sonnet');
  });

  testWidgets(
    'borrowed Codex profile in NewChatSheet offers full models and efforts via fallbackKnownModels even on default model',
    (tester) async {
      final client = _FakeNewChatClient(
        overviewBody: {
          'home': '/data/data/com.termux/files/home',
          'recent': ['/data/data/com.termux/files/home/proj'],
          'providers': [
            {'id': 'codex', 'name': 'Codex', 'available': true},
          ],
          'accounts': [
            {
              'provider': 'codex',
              'account': 'borrower-1234',
              'name': 'Codex · Default (from Laptop)',
              'group': 'Borrowed Profiles',
              'borrowed_from': 'Laptop',
              'hold_state': 'borrowed',
            },
          ],
          'quotas': [
            {
              'provider': 'codex',
              'account': 'borrower-1234',
              'borrowed_from': 'Laptop',
              'hold_state': 'borrowed',
              'limits': [
                {'window': '5h', 'used_percent': 15},
              ],
            },
          ],
          'known_models': const {},
          'profile_groups': [
            'Paid Profiles',
            'Free Profiles',
            'Borrowed Profiles',
          ],
        },
        quotaFuture: Future.value(const {'quotas': []}),
      );

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: NewChatSheet(
              cwd: '/home/afzl/covey',
              client: client,
              host: const ChatHost(null, 'POCO'),
              fallbackKnownModels: const {
                'codex': {
                  'models': [
                    {
                      'id': 'gpt-5.4',
                      'name': 'gpt-5.4',
                      'efforts': ['low', 'medium', 'high', 'xhigh'],
                    },
                    {
                      'id': 'gpt-5.4-mini',
                      'name': 'gpt-5.4-mini',
                      'efforts': ['low', 'medium', 'high'],
                    },
                  ],
                  'model': 'gpt-5.4',
                  'effort': 'high',
                },
              },
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // Borrowed profile is auto-selected with an explicit model & effort (never "Default").
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-borrower-1234-badge')),
        findsOneWidget,
      );
      expect(find.textContaining('Default'), findsNothing);

      final modelChip = find.byKey(
        const ValueKey('new-chat-model-codex-borrower-1234'),
      );
      expect(modelChip, findsOneWidget);
      expect(find.text('gpt-5.4 · high'), findsOneWidget);
      await tester.ensureVisible(modelChip);
      await tester.tap(modelChip);
      await tester.pumpAndSettle();

      // The borrowed sign-in's known model list is offered with no Default option.
      expect(find.byKey(const ValueKey('model-default')), findsNothing);
      expect(find.text('gpt-5.4'), findsOneWidget);
      expect(find.text('gpt-5.4-mini'), findsOneWidget);
      expect(find.byKey(const ValueKey('effort-low')), findsOneWidget);
      expect(find.byKey(const ValueKey('effort-high')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('effort-xhigh')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('model-use')));
      await tester.pumpAndSettle();

      expect(find.text('gpt-5.4 · xhigh'), findsOneWidget);

      final startBtn = find.byKey(const ValueKey('new-chat-start'));
      await tester.ensureVisible(startBtn);
      await tester.tap(startBtn);
      await tester.pumpAndSettle();

      expect(client.creates, hasLength(1));
      final payload = client.creates.single as Map<String, dynamic>;
      expect(payload['provider'], 'codex');
      expect(payload['account'], 'borrower-1234');
      expect(payload['model'], 'gpt-5.4');
      expect(payload['effort'], 'xhigh');
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets(
    'lent-out profile is non-selectable in NewChatSheet and clearly marked Lent to device',
    (tester) async {
      final client = _FakeNewChatClient(
        overviewBody: {
          'home': '/home/afzl',
          'recent': ['/home/afzl/@Projects/mine/covey'],
          'providers': [
            {'id': 'codex', 'name': 'Codex', 'available': true},
          ],
          'accounts': [
            {
              'provider': 'codex',
              'account': 'hrm',
              'name': 'Codex · hrm',
              'group': 'Paid Profiles',
              'lent_to': 'POCO X6 Pro 5G',
              'hold_state': 'lent',
            },
            {
              'provider': 'codex',
              'account': 'osama',
              'name': 'Codex · osama',
              'group': 'Paid Profiles',
            },
          ],
          'quotas': [
            {
              'provider': 'codex',
              'account': 'hrm',
              'plan': 'plus',
              'lent_to': 'POCO X6 Pro 5G',
              'hold_state': 'lent',
              'limits': [
                {'window': '5h', 'used_percent': 10},
              ],
            },
            {
              'provider': 'codex',
              'account': 'osama',
              'plan': 'plus',
              'limits': [
                {'window': '5h', 'used_percent': 20},
              ],
            },
          ],
          'profile_groups': [
            'Paid Profiles',
            'Free Profiles',
            'Borrowed Profiles',
          ],
        },
        quotaFuture: Future.value(const {'quotas': []}),
      );

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: NewChatSheet(
              cwd: '/home/afzl/covey',
              client: client,
              host: const ChatHost(null, 'probook-450-g9'),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.textContaining('On POCO X6 Pro 5G'), findsOneWidget);

      // Lent-out profile is skipped; available sibling is auto-selected instead.
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-hrm-badge')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-osama-badge')),
        findsOneWidget,
      );

      // Tapping the lent-out profile must NOT select it.
      await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-hrm')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-hrm-badge')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-osama-badge')),
        findsOneWidget,
      );
      expect(tester.takeException(), isNull);
    },
  );

  test('formatWorkedDuration, formatLastWorkedAgo and FolderChatSummary compute exact folder stats', () {
    expect(formatWorkedDuration(0), '0s');
    expect(formatWorkedDuration(42000), '42s');
    expect(formatWorkedDuration(252000), '4m 12s');
    expect(formatWorkedDuration(8100000), '2h 15m');

    final now = DateTime.fromMillisecondsSinceEpoch(1_700_000_000_000);
    expect(
      formatLastWorkedAgo(now.millisecondsSinceEpoch - 5 * 60 * 1000, now),
      '5m ago',
    );
    expect(
      formatLastWorkedAgo(now.millisecondsSinceEpoch - 2 * 3600 * 1000, now),
      '2h ago',
    );

    final summary = FolderChatSummary.fromChats([
      {
        'id': 'c1',
        'provider': 'claude',
        'title': 'Older chat',
        'status': 'idle',
        'worked_ms': 3600 * 1000, // 1h
        'last_turn_ms': 120 * 1000, // 2m
        'last_worked': now.millisecondsSinceEpoch - 2 * 3600 * 1000,
      },
      {
        'id': 'c2',
        'provider': 'codex',
        'title': 'Latest work',
        'status': 'idle',
        'worked_ms': 18 * 60 * 1000, // 18m
        'last_turn_ms': 252 * 1000, // 4m 12s
        'last_worked': now.millisecondsSinceEpoch - 5 * 60 * 1000,
      },
    ], now);

    expect(summary.lastChatTitle, 'Latest work');
    expect(summary.lastChatProvider, 'codex');
    expect(summary.lastRunMs, 252 * 1000);
    expect(summary.lastChatTotalMs, 18 * 60 * 1000);
    expect(summary.allChatsTotalMs, (60 + 18) * 60 * 1000);
    expect(summary.lastWorkedMs, now.millisecondsSinceEpoch - 5 * 60 * 1000);
    expect(summary.chatCount, 2);
  });

  testWidgets(
    'a chat between turns with background shells or subagents shows its folder as in background, not idle',
    (tester) async {
      final now = DateTime.fromMillisecondsSinceEpoch(1_700_000_000_000);
      Map<String, dynamic> chat(String id, String status, int bg) => {
        'id': id,
        'provider': 'claude',
        'title': 'Continue and keep working',
        'status': status,
        'background': bg,
        'last_worked': now.millisecondsSinceEpoch - 60 * 1000,
      };
      final summary = FolderChatSummary.fromChats([
        chat('a', 'idle', 2),
        chat('b', 'idle', 0),
        chat('c', 'sleeping', 3), // its process ended: that work died with it
      ], now);
      expect(summary.backgroundCount, 1);
      expect(summary.workingCount, 0);
      expect(isChatActive(chat('a', 'idle', 2)), isTrue);
      expect(isChatActive(chat('c', 'sleeping', 3)), isFalse);
      for (final width in const [280.0, 360.0]) {
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: SizedBox(
                width: width,
                child: FolderChatTile(
                  tileKey: const ValueKey(
                    'project-null|/home/afzl/@Projects/mine/reverse-eng/rok',
                  ),
                  folderName: 'rok',
                  fullPath: '/home/afzl/@Projects/mine/reverse-eng/rok',
                  summary: summary,
                  now: now,
                  onTap: () {},
                  onNewChat: () {},
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('Background'), findsOneWidget);
        expect(tester.takeException(), isNull, reason: 'at $width dp');
      }
    },
  );

  testWidgets(
    'FolderChatTile renders folder title, last chat subtitle, run/chat/all working times and last worked cleanly at 280 dp and 360 dp',
    (tester) async {
      final now = DateTime.fromMillisecondsSinceEpoch(1_700_000_000_000);
      final summary = FolderChatSummary.fromChats([
        {
          'id': 'c1',
          'provider': 'claude',
          'title': 'Older refactor',
          'status': 'idle',
          'worked_ms': 2 * 3600 * 1000,
          'last_turn_ms': 90 * 1000,
          'last_worked': now.millisecondsSinceEpoch - 3 * 3600 * 1000,
        },
        {
          'id': 'c2',
          'provider': 'codex',
          'title': 'UI Profile Management and Workspaces',
          'status': 'idle',
          'worked_ms': 18 * 60 * 1000,
          'last_turn_ms': 252 * 1000,
          'last_worked': now.millisecondsSinceEpoch - 5 * 60 * 1000,
        },
      ], now);

      for (final width in const [280.0, 360.0]) {
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: SizedBox(
                width: width,
                child: FolderChatTile(
                  tileKey: const ValueKey(
                    'project-null|/home/afzl/@Projects/mine/covey',
                  ),
                  folderName: 'covey',
                  fullPath: '/home/afzl/@Projects/mine/covey',
                  summary: summary,
                  now: now,
                  isCurrentFolder: true,
                  onTap: () {},
                  onNewChat: () {},
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.text('covey'), findsOneWidget);
        expect(
          find.text('UI Profile Management and Workspaces'),
          findsOneWidget,
        );
        expect(find.text('Run 4m 12s'), findsOneWidget);
        expect(find.text('Last chat 18m'), findsOneWidget);
        expect(find.text('All 2h 18m'), findsOneWidget);
        expect(find.text('5m ago'), findsOneWidget);
        expect(tester.takeException(), isNull);
      }
    },
  );

  testWidgets(
    'Quick Chat tile renders pinned at top with manage menu and NewChatSheet defaults to Quick Chat when home is excluded',
    (tester) async {
      tester.view.physicalSize = const Size(360, 760);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final now = DateTime.fromMillisecondsSinceEpoch(1_700_000_000_000);
      var pinnedTapped = 0;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SizedBox(
              width: 360,
              child: Column(
                children: [
                  FolderChatTile(
                    tileKey: const ValueKey('project-null|__quick__'),
                    folderName: 'Quick Chat',
                    fullPath: '',
                    summary: FolderChatSummary.fromChats(const [], now),
                    now: now,
                    isQuickChat: true,
                    onTap: () {},
                    onNewChat: () {},
                  ),
                  FolderChatTile(
                    tileKey: const ValueKey(
                      'project-null|/home/afzl/@Projects/mine/covey',
                    ),
                    folderName: 'covey',
                    fullPath: '/home/afzl/@Projects/mine/covey',
                    summary: FolderChatSummary.fromChats(const [
                      {
                        'id': 'c1',
                        'provider': 'claude',
                        'title': 'Work',
                        'status': 'idle',
                        'worked_ms': 60000,
                      },
                    ], now),
                    now: now,
                    isPinned: false,
                    onTap: () {},
                    onNewChat: () {},
                    onTogglePin: () => pinnedTapped++,
                  ),
                ],
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Quick Chat'), findsOneWidget);
      expect(find.text('Chat without a project'), findsOneWidget);
      await tester.tap(find.byTooltip('Manage covey'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Pin folder'));
      await tester.pumpAndSettle();
      expect(pinnedTapped, 1);

      await tester.tap(find.byTooltip('Manage covey'));
      await tester.pumpAndSettle();
      expect(find.text('Remove chats in this folder…'), findsNothing);
      await tester.tap(find.text('Pin folder'));
      await tester.pumpAndSettle();

      // NewChatSheet with only home in recent defaults to Quick Chat and sends quick: true.
      final client = _FakeNewChatClient(
        overviewBody: {
          'home': '/home/afzl',
          'recent': ['/home/afzl'],
          'providers': [
            {'id': 'agy', 'name': 'Antigravity', 'available': true},
          ],
          'accounts': [
            {
              'provider': 'agy',
              'account': '',
              'name': 'Antigravity',
              'group': 'Free Profiles',
            },
          ],
          'quotas': const [],
          'known_models': const {},
          'profile_groups': const ['Free Profiles'],
        },
        quotaFuture: Future.value(const {'quotas': []}),
      );
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: NewChatSheet(
              client: client,
              host: const ChatHost(null, 'This device'),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Quick Chat'), findsOneWidget);
      expect(find.text('/home/afzl'), findsNothing);
      expect(
        find.byKey(const ValueKey('new-chat-agent-agy-badge')),
        findsOneWidget,
      );
      await _chooseCustomModel(tester, 'agy', 'gemini-3-pro');
      await tester.tap(find.byKey(const ValueKey('new-chat-start')));
      await tester.pumpAndSettle();
      final created = client.creates.last as Map;
      expect(created['quick'], isTrue);
      expect(created['cwd'], isNull);
    },
  );

  test('a project you just finished working in stays on top; never-worked folders keep their order', () {
    const quick = 'null|__quick__';
    const waydroid = 'null|/home/afzl/@Projects/mine/waydroid-manager';
    const covey = 'null|/home/afzl/@Projects/mine/covey';
    const old = 'null|/home/afzl/@Projects/old';
    const never1 = 'null|/home/afzl/@Projects/never-a';
    const never2 = 'null|/home/afzl/@Projects/never-b';
    const times = {covey: 900, waydroid: 800, old: 100};
    // Nothing is working any more: the two projects worked in today lead, newest first, and
    // waydroid-manager does not fall back to where it started.
    final order = orderFolderKeys(
      allKeys: const [quick, never1, old, never2, waydroid, covey],
      primaryQuickKey: quick,
      pinnedKeys: const [],
      isWorking: (_) => false,
      lastWorkedMs: (k) => times[k] ?? 0,
    );
    expect(order, const [quick, covey, waydroid, old, never1, never2]);
    // A working folder leads the others, most recent first among working ones.
    final working = orderFolderKeys(
      allKeys: const [quick, covey, waydroid, old],
      primaryQuickKey: quick,
      pinnedKeys: const [],
      isWorking: (k) => k == old || k == waydroid,
      lastWorkedMs: (k) => times[k] ?? 0,
    );
    expect(working, const [quick, waydroid, old, covey]);
  });

  test('working folder stays promoted above idle folders even when not currently open, and active chats stay on top inside a folder', () {
    const quick = 'null|__quick__';
    const pinned = 'null|/home/afzl/@Projects/pinned';
    const newerIdle = 'null|/home/afzl/@Projects/newer-idle';
    const lastOpenedIdle = 'null|/home/afzl/@Projects/last-opened';
    const workingCovey = 'null|/home/afzl/@Projects/mine/covey';
    const olderIdle = 'null|/home/afzl/@Projects/older-idle';

    // Even when covey sits near the bottom in start order and another folder was last opened,
    // covey stays promoted right after Quick Chat and pinned folders while working.
    final order = orderFolderKeys(
      allKeys: const [
        quick,
        newerIdle,
        lastOpenedIdle,
        pinned,
        workingCovey,
        olderIdle,
      ],
      primaryQuickKey: quick,
      pinnedKeys: const [pinned],
      isWorking: (k) => k == workingCovey,
      currentFolderKey: lastOpenedIdle,
    );
    expect(order, const [
      quick,
      pinned,
      workingCovey,
      lastOpenedIdle,
      newerIdle,
      olderIdle,
    ]);

    // Inside a folder, an older working/starting/waiting chat stays above newer idle chats
    // while preserving stable relative order within each group.
    final folderChats = [
      {'id': 'newest-idle', 'status': 'sleeping'},
      {'id': 'newer-working', 'status': 'working'},
      {'id': 'mid-idle', 'status': 'idle'},
      {'id': 'older-starting', 'status': 'starting'},
      {'id': 'oldest-live-turn', 'status': 'idle', 'turn_started': 12345},
    ];
    final ordered = orderFolderChats(folderChats, (c) => c);
    expect(
      [for (final c in ordered) c['id']],
      const [
        'newer-working',
        'older-starting',
        'oldest-live-turn',
        'newest-idle',
        'mid-idle',
      ],
    );
  });

  test(
    'an account with a used-up window has no quota left until it resets',
    () {
      final now = DateTime.utc(2026, 12, 16, 12);
      final later = now.millisecondsSinceEpoch ~/ 1000 + 3600;
      final earlier = now.millisecondsSinceEpoch ~/ 1000 - 60;
      Map q(List<Map> limits) => {'limits': limits};
      expect(
        quotaUsedUp(
          q([
            {'window': 'week', 'used_percent': 100, 'resets_at': later},
          ]),
          now: now,
        ),
        isTrue,
      );
      expect(
        quotaUsedUp(
          q([
            {'window': 'week', 'used_percent': 100, 'resets_at': earlier},
          ]),
          now: now,
        ),
        isFalse,
        reason: 'a window that has reset has quota again',
      );
      expect(
        quotaUsedUp(
          q([
            {'window': '5h', 'used_percent': 40},
          ]),
          now: now,
        ),
        isFalse,
      );
      expect(
        quotaUsedUp(
          q([
            {'window': 'Week · Claude (other models)', 'used_percent': 100},
          ]),
          now: now,
        ),
        isFalse,
        reason: "Antigravity's other-model windows do not empty the account",
      );
      expect(
        usableFirst([
          {
            'n': 'spent',
            'quota': q([
              {'window': 'month', 'used_percent': 100},
            ]),
          },
          {
            'n': 'ok',
            'quota': q([
              {'window': '5h', 'used_percent': 10},
            ]),
          },
        ], (t) => t['quota'] as Map).map((t) => t['n']),
        ['ok', 'spent'],
      );
    },
  );

  testWidgets(
    'the Limits panel puts accounts with no quota left last, dimmed',
    (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SizedBox(
              width: 360,
              child: AccountLimitsPanel(
                open: true,
                onToggle: () {},
                quotas: const [
                  {
                    'provider': 'codex',
                    'account': 'spent',
                    'limits': [
                      {'window': '5h', 'used_percent': 0},
                      {'window': 'week', 'used_percent': 100},
                    ],
                  },
                  {
                    'provider': 'codex',
                    'account': 'fresh',
                    'limits': [
                      {'window': '5h', 'used_percent': 0},
                      {'window': 'week', 'used_percent': 20},
                    ],
                  },
                ],
              ),
            ),
          ),
        ),
      );
      final spent = find.byKey(const ValueKey('sidebar-limit-codex-spent'));
      final fresh = find.byKey(const ValueKey('sidebar-limit-codex-fresh'));
      expect(
        tester.getTopLeft(fresh).dy,
        lessThan(tester.getTopLeft(spent).dy),
      );
      expect(
        find.ancestor(of: spent, matching: find.byType(Opacity)),
        findsWidgets,
      );
      expect(
        find.ancestor(of: fresh, matching: find.byType(Opacity)),
        findsNothing,
      );
    },
  );

  testWidgets(
    'NewChatSheet auto-selects last_profile with model, effort and permission mode and never shows Default',
    (tester) async {
      final client = _FakeNewChatClient(
        overviewBody: {
          'home': '/home/afzl',
          'recent': ['/home/afzl/@Projects/mine/covey'],
          'providers': [
            {'id': 'claude', 'name': 'Claude Code', 'available': true},
            {'id': 'codex', 'name': 'Codex', 'available': true},
          ],
          'accounts': [
            {
              'provider': 'codex',
              'account': '',
              'name': 'Codex · Default',
              'group': 'Paid Profiles',
              'active': true,
            },
            {
              'provider': 'claude',
              'account': 'hsaan',
              'name': 'Claude Code · hsaan',
              'group': 'Paid Profiles',
            },
          ],
          'last_profile': {
            'provider': 'claude',
            'account': 'hsaan',
            'model': 'opus',
            'effort': 'high',
            'mode': 'acceptEdits',
          },
          'last_choices': {
            'claude/hsaan': {
              'model': 'opus',
              'effort': 'high',
              'mode': 'acceptEdits',
            },
          },
          'modes': {
            'claude': [
              {'id': 'default', 'name': 'Ask'},
              {'id': 'acceptEdits', 'name': 'Accept edits'},
              {'id': 'bypassPermissions', 'name': 'YOLO'},
            ],
          },
          'known_models': {
            'claude/hsaan': {
              'models': [
                {
                  'id': 'opus',
                  'name': 'Opus',
                  'efforts': ['low', 'high'],
                },
                {
                  'id': 'sonnet',
                  'name': 'Sonnet',
                  'efforts': ['low', 'high'],
                },
              ],
            },
            'codex': {
              'models': [
                {
                  'id': 'gpt-5.4',
                  'name': 'gpt-5.4',
                  'efforts': ['low', 'high'],
                },
              ],
            },
          },
          'quotas': const [],
          'profile_groups': const ['Paid Profiles', 'Free Profiles'],
        },
        quotaFuture: Future.value(const {'quotas': []}),
      );

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: NewChatSheet(
              cwd: '/home/afzl/covey',
              client: client,
              host: const ChatHost(null, 'Laptop'),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // last_profile wins over active: true, restoring profile, model, effort and permission mode.
      expect(
        find.byKey(const ValueKey('new-chat-agent-claude-hsaan-badge')),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-badge')),
        findsNothing,
      );
      expect(find.text('Opus · high'), findsOneWidget);
      expect(find.text('Accept edits'), findsOneWidget);
      // Never shows the word Default anywhere (not on profiles, models, or permission mode).
      expect(find.textContaining('Default'), findsNothing);
      expect(find.textContaining('default model'), findsNothing);
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets(
    'SigninsSheet shows explicit profile and model labels without Default',
    (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SigninsSheet(
              info: const {
                'provider': 'codex',
                'account': '',
                'model': '',
                'effort': '',
              },
              targets: const [
                {
                  'provider': 'codex',
                  'account': '',
                  'name': 'Codex · Default',
                  'group': 'Paid Profiles',
                },
                {
                  'provider': 'claude',
                  'account': 'ch',
                  'name': 'Claude Code · ch',
                  'group': 'Paid Profiles',
                },
              ],
              knownModels: const {
                'codex': {
                  'models': [
                    {
                      'id': 'gpt-5.4',
                      'name': 'gpt-5.4',
                      'efforts': ['low', 'high'],
                    },
                  ],
                },
              },
              lastChoices: const {
                'codex': {'model': 'gpt-5.4', 'effort': 'high'},
              },
              profileGroups: const ['Paid Profiles', 'Free Profiles'],
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('gpt-5.4 · high'), findsOneWidget);
      expect(find.textContaining('Default'), findsNothing);
      expect(find.textContaining('default model'), findsNothing);
      expect(tester.takeException(), isNull);
    },
  );
}
