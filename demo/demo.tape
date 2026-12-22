# The RFC demo shown at the top of the README.
#
#   vhs demo/demo.tape          (from the repository root; needs vhs, ttyd, ffmpeg, z3)
#
# It records `PACE=1 bash demo/run.sh`: every command on screen is the command
# that runs. Nothing here is simulated.
Output demo/demo.gif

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
Type "go build -o nomos ./cmd/nomos && export PACE=1 && clear"
Enter
Sleep 4s
Show

Type "bash demo/run.sh"
Enter
Sleep 64s
