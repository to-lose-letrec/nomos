# The interactive review session shown in the README.
#
#   vhs demo/review.tape        (from the repository root; needs vhs, ttyd, ffmpeg, z3)
#
# Everything typed below is typed for real into `nomos review`; nothing is
# simulated. The reading of each sentence comes from the committed fixtures in
# demo/review/lifts/, placed where the stub backend looks by default.
Output demo/review.gif

Set Shell bash
Set FontSize 16
Set Width 1240
Set Height 860
Set Padding 24
Set Margin 36
Set MarginFill "#6C5CE7"
Set BorderRadius 12
Set WindowBar Colorful
Set Theme "Catppuccin Mocha"
Set TypingSpeed 45ms
Set CursorBlink false

Hide
Type "go build -o nomos ./cmd/nomos && export PATH=$PWD:$PATH && W=$(mktemp -d) && cp demo/review/policy.md $W/ && mkdir $W/.nomos && cp -r demo/review/lifts $W/.nomos/stub-lifts && cd $W && clear"
Enter
Sleep 4s
Show

Type "cat policy.md"
Enter
Sleep 6s

Type "nomos review policy.md"
Enter
Sleep 8s

# The proven contradiction: narrow the logging rule.
Type "1"
Sleep 600ms
Enter
Sleep 7s

# Export: verification is not the only route. Recorded as a decision.
Type "n"
Sleep 600ms
Enter
Sleep 7s

# Backups: purge and delete are the same act. z3 proves the conflict.
Type "y"
Sleep 600ms
Enter
Sleep 8s

# None of the offered fixes fits: reword line 17.
Type "r"
Sleep 600ms
Enter
Sleep 1500ms
Type "17"
Sleep 600ms
Enter
Sleep 1500ms
Type@30ms "When the retention period has elapsed and no restore is in progress, the service shall purge backup copies."
Sleep 800ms
Enter
Sleep 9s

# Write the revised policy and the decision.
Type "y"
Sleep 600ms
Enter
Sleep 5s

Type "nomos check --interpret=on --answers policy.answers.json policy.md"
Enter
Sleep 7s
