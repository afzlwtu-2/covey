/// The countdown on an attended question: how long until Covey answers it with the recommended option, or that the question waits because the owner started to answer.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';

/// "1:05" for the time left (never below 0:00).
String answerTimeLeft(int answerAt, DateTime now) {
  final left = answerAt - now.millisecondsSinceEpoch;
  final s = left <= 0 ? 0 : (left + 999) ~/ 1000;
  return '${s ~/ 60}:${'${s % 60}'.padLeft(2, '0')}';
}

class AnswerTimer extends StatefulWidget {
  const AnswerTimer({
    super.key,
    required this.answerAt,
    required this.held,
    required this.onStop,
  });

  /// When Covey answers (Unix ms); 0: it does not.
  final int answerAt;

  /// The owner typed or picked something, so the question waits for them.
  final bool held;
  final VoidCallback onStop;

  @override
  State<AnswerTimer> createState() => _AnswerTimerState();
}

class _AnswerTimerState extends State<AnswerTimer> {
  Timer? _tick;

  bool get _running => widget.answerAt > 0 && !widget.held;

  @override
  void initState() {
    super.initState();
    _sync();
  }

  @override
  void didUpdateWidget(AnswerTimer old) {
    super.didUpdateWidget(old);
    _sync();
  }

  void _sync() {
    if (!_running) {
      _tick?.cancel();
      _tick = null;
      return;
    }
    _tick ??= Timer.periodic(const Duration(seconds: 1), (_) {
      if (mounted) setState(() {});
    });
  }

  @override
  void dispose() {
    _tick?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    if (widget.answerAt <= 0 && !widget.held) return const SizedBox.shrink();
    final p = AgentsPalette.of(context);
    if (!_running) {
      return Tooltip(
        message: 'You started to answer, so Covey will not answer for you.',
        child: AgentsPill(
          icon: Icons.timer_off_outlined,
          label: 'Waits for you',
          color: p.muted,
        ),
      );
    }
    final now = DateTime.now();
    final left = answerTimeLeft(widget.answerAt, now);
    final soon = widget.answerAt - now.millisecondsSinceEpoch <= 15000;
    return Tooltip(
      message:
          'Covey picks the recommended answer then. Typing, choosing an option '
          'or tapping here stops the timer.',
      child: Semantics(
        button: true,
        label: 'Auto-answer in $left. Tap to stop.',
        excludeSemantics: true,
        child: InkWell(
          borderRadius: BorderRadius.circular(999),
          onTap: widget.onStop,
          child: SizedBox(
            height: 32,
            child: Center(
              widthFactor: 1,
              child: AgentsPill(
                icon: Icons.timer_outlined,
                label: 'Auto-answer in $left · Stop',
                color: soon ? p.danger : p.warning,
              ),
            ),
          ),
        ),
      ),
    );
  }
}
