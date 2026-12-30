# Remote control from a phone

An agent asks a question while you are on the couch, at the other end of the flat, or at the coffee machine. neonmux can put your terminals on your iPhone: pick one, read it, answer it. The phone does not run a web terminal of its own. The daemon sends the screen it already keeps for each terminal, and the app draws it on a canvas with Iosevka Term and the colors of a neonmux theme, box drawing included. It works with the window closed, since the daemon serves the phone alone.

- **Terminals**: every terminal of the daemon, garage included, with its directory and its agent state. Agents blocked on a question come first.
- **New terminal**: `+ New terminal` opens a shell in your home directory, which shows up as a new pane on the desktop (in the garage if no window is open).
- **Typing**: the text field grows up to five lines and sends its text followed by `enter` when you press the `⏎` button next to it. The keyboard's return is a new line in the field. The return goes a moment after the text, since a program that reads both at once can take it for a new line (Claude Code does, with a long text). A text pasted over several lines goes as a bracketed paste when the program asked for it, so a shell does not run it line by line and Claude gets it in one block. Above the field, a row of keys the iOS keyboard lacks: `esc`, `tab`, `ctrl`, `⇧`, `alt`, `^C`, the four arrows and backspace. They all go to the terminal, even with text in the field. `ctrl`, `⇧` and `alt` hold for the next key, from the row or the keyboard. With one of them armed, `⏎` is a key for the terminal (`⇧` then `⏎` for shift+enter). Backspace repeats while held. `^C` needs a long press, since it can end an agent; for the next 3 seconds a tap sends a second one, for the programs that ask for it twice.
- **Agents waiting**: a dot in the title gives the state of this terminal's agent, next to its place among the terminals (`2/3`). An agent waiting in another terminal shows as a banner that leads to it. When this terminal's agent asks a question and its menu is on screen (`1. Yes`, `2. No`, or a `(y/n)`), its answers become buttons above the keys.
- **Reading view**: the book button shows the conversation of the terminal's agent (Claude Code, Codex, Gemini's Antigravity CLI or agentkit) as text, its markdown rendered, in place of the terminal. `A−` and `A+` change its text size, kept on the phone.
- **Car mode**: talk to the agent and hear it answer, see [below](#car-mode).
- **Notifications**: see [below](#notifications).
- **Scrolling**: one finger scrolls the scrollback. In a full-screen program (Claude Code, nvim, less), the same gesture goes to the program, as wheel events when it reads the mouse and as arrow keys otherwise, the way the window does it. Two fingers zoom up to 3×. "Copy" puts the visible text on the clipboard. A long press selects a line and dragging extends the selection, by whole lines, for its own Copy button.
- **Switching terminals**: a double tap goes to the next terminal on the right half of the screen and to the previous one on the left, in the order of the list, blocked agents first. Switching resets the zoom, and with a single terminal the double tap only does that. Terminals slide from one to the other, which the terminal list can turn off.
- **Size**: the last side used decides. Selecting a terminal on the phone, or typing into it, resizes it to the phone. A double tap only shows the terminal at its size at first, and resizes it after 0.6 s on it, so going through the terminals leaves the others alone. Typing in the window gives its terminals their size back. Meanwhile the other side shows the terminal at the size it was given.
- **Themes**: the ten neonmux themes are on the phone too. You pick one for the whole app in Settings (⚙), or "Follow the desktop" to take the theme of the machine you are connected to.
- **Connection**: when the connection drops or the machine cannot be reached, the terminal goes grey and the keys are off, so nothing is typed into the void, and the app tries again for as long as it is on screen. What you were typing stays in the field.
- **Resume**: iOS cuts the connection as soon as the app goes to the background. Coming back within 5 minutes reconnects without Face ID, for up to 12 hours after the last Face ID. The terminal is hidden as soon as the app leaves the screen and comes back once the phone has authenticated, so nothing shows behind Face ID.

One app serves every machine you pair, and one machine can be paired with several phones. A machine with several addresses (Tailscale and the LAN) is tried on each of them, starting with the last one that worked.

## Security

Whoever gets this channel types into your shells, so security comes first:

- **Off by default.** Nothing listens until you turn it on, and it turns itself off after 30 minutes without a phone connected.
- **Private addresses only.** The daemon listens on the LAN (RFC 1918) and Tailscale addresses of the machine, never on a public interface, and drops any connection from another address. The daemon only opens a socket on Tailscale's 100.64.0.0/10 range on a Tailscale interface, since some carriers hand out the same range on their own links; a connection from that range is still accepted on a LAN socket, and has to authenticate like any other. Anyone on the same network can reach the port, which matters on a public Wi-Fi: authentication is what stands there. The page server listens on 127.0.0.1 only, and on a Unix socket in the state directory on Linux.
- **WebTransport with a pinned certificate.** The phone connects over HTTP/3 (QUIC, TLS 1.3) to a self-signed certificate whose fingerprint it received when pairing. No certificate authority is involved, and another certificate fails the connection. The daemon keeps a year of 13-day certificates, a new one every week, and hands the phone the updated list on each connection.
- **Pairing in front of the machine.** It starts from the desktop, which shows a QR code valid for 5 minutes and usable once (a wrong token is refused without closing the pairing). The phone scans it from inside the app, then both screens show a 6-digit code that you confirm on the desktop. Without that confirmation, the pairing is rejected.
- **A passkey per phone.** Pairing creates a passkey (Face ID) on the phone, and the machine keeps its public key. Every connection signs a fresh challenge with it, and the daemon checks the signature, the origin of the app and the relying party. The 5-minute resume relies on a non-exportable session key held by the app, which the daemon forgets when it restarts, when remote control turns off and when the phone is revoked.
- **Nothing before authentication.** Until the phone has proved who it is, the daemon answers nothing but the handshake, a random challenge: no machine name, no terminal list, no screen. A connection has a minute to authenticate, and its messages are capped at 64 KiB until then.
- **Rate limits.** 5 failed handshakes in a minute ban an address for a minute. Connections waiting for their handshake are capped per address and in total, and at most 4 phones are connected at once. An authenticated phone opens at most 5 terminals a minute, and switches terminals at most 4 times a second.
- **Revoking** a phone cuts its connection at once.

Whoever serves the page controls the app, and through it what the phone signs on every machine paired from it. On Linux `tailscale serve` therefore points at a Unix socket only your user and root can reach. On macOS it stays on the loopback port, since the Tailscale app runs sandboxed: while remote control is off, another account on that Mac could take the port, so do not serve the page from a Mac shared with people you do not trust.

The window drives remote control through the daemon's socket, which only your user can open. Any program running as your user can drive the window protocol and could pair a phone, the same trust boundary as `~/.ssh/authorized_keys`.

The bottom bar shows `remote` while it is on, and the names of the phones connected. Passkeys on iOS are synced through the iCloud keychain (end-to-end encrypted), so the key is not confined to the phone.

## Notifications

iOS cuts the connection as soon as the app leaves the screen, so only a notification can tell you an agent is waiting. Turn on "Notify when an agent is waiting" in Settings (⚙), from the app on the home screen. Each machine starts once you have connected to it with the option on, and a tap on the notification opens that terminal.

- **It goes through Apple.** This is the one thing remote control sends outside your machines: Web Push on an iPhone goes through Apple's push service. The daemon only posts to `*.push.apple.com`, and the content (machine, terminal, what the agent asks) is encrypted for the phone (RFC 8291). Apple learns that a notification was sent, and when.
- **Off by default**, for each phone. The subscription is kept in `remote/push.json`, readable by your user only, and forgotten when the phone is revoked or turns it off.
- **Only when it helps.** No notification while the phone has the app open on that machine, nor in the 2 minutes after a key was typed in a window. Remote control must be on.
- **On demand**: `neonmux push [message]`, typed in a pane (by an agent at the end of a long task, say), notifies the subscribed phones at once, named after that pane ("claude: tests pass"). It does not hold back when someone is at the machine or the app is open, since it was asked, and it says how many phones it reached. Remote control must be on.
- What the agent asks can show on the lock screen: iOS's "Show Previews" setting decides.

## Setting it up

The app is a PWA: a web page added to the home screen, which opens full screen and works offline from its cache. It must be opened once over HTTPS from an address the phone trusts, and neonmux uses `tailscale serve` for that, so at least one of your machines needs [Tailscale](https://tailscale.com) (with HTTPS certificates enabled in the tailnet). The page is served by your own machine, never by a third party. Other machines are then reached directly, over Tailscale or a LAN address, with no Tailscale needed on them. It needs a recent iOS, whose Safari supports WebTransport with pinned certificates.

1. Turn it on: `neonmux remote on`, or "Remote: enable" in the palette.
2. Publish the page on the tailnet. `neonmux remote status` prints the exact command, with the defaults:

   ```sh
   # Linux
   tailscale serve --bg --https=9006 unix:$HOME/.local/state/neonmux/remote/page.sock
   # macOS
   tailscale serve --bg --https=9006 http://127.0.0.1:8006
   ```

   Moving an existing setup from the port to the socket keeps the same address, so the phones stay paired.

3. On the iPhone, open `https://<machine>.<tailnet>.ts.net:9006` in Safari, then Share, "Add to Home Screen". Open the app from the home screen from then on: Safari and the installed app do not share their storage.
4. Open the UDP port in the firewall. On Linux with firewalld, the port must be open in the zone of your LAN: `sudo firewall-cmd --add-port=8007/udp --permanent`, then `sudo firewall-cmd --reload`. macOS asks whether to accept incoming connections the first time remote control is turned on.
5. Pair: "Remote: pair a phone" in the palette shows the QR code. In the app, "Pair a machine" opens the camera. Scan the code, name the phone, accept Face ID, check that the 6-digit code matches the one on the desktop and press `enter` there (`esc` cancels).

Pairing needs the window, for the QR code and the confirmation. The rest works with the window closed. "Remote: devices" lists the paired phones (`d` revokes one), and "Remote: regenerate identity" makes a new certificate series and unpairs every phone.

## When a machine is not reachable

Pairing again is not the answer, the passkey still works. The app keeps trying on its own, and the machine's details (ⓘ) say why each address failed. `neonmux remote status` counts the handshakes started since the last phone was accepted: none means the phone's packets do not reach the machine (network, firewall), some mean they do and the handshake does not finish.

- **The machine restarted.** Remote control is off after a real restart of the daemon (a reboot, say; a hot restart keeps it). Turn it on with `neonmux remote on`, or set `"remote": true` to have it on from the start. With that setting, the daemon keeps running without a window and restores the terminals of the last layout when it starts, provided something starts it at boot.
- **Its address changed.** The app learns the current addresses each time it connects, and keeps the ones it knew. A machine with only a LAN address that changed while the phone was away cannot be found: Tailscale on that machine gives it an address that stays, otherwise a pairing brings the new one.

## Language

The app is in English or in French. It follows the phone's language; Settings, Language, chooses another. The notifications come in the same language. What the car mode says out loud about the other agents stays in French, like gladyss's voices.

## Car mode

In the reading view, the car button turns the phone into something you can use without reading: the screen stays on, the text gets bigger, and a large microphone button sits at the bottom. The bars on its sides follow the voices, in the two accents of the theme: one when you talk, the other when the agent does.

- **Talking**: a tap on the microphone listens, and the words show as they are understood. The message goes by itself after 4 seconds without a new word, or at once on a second tap; the cross drops it. It is written to the terminal followed by `enter`, as if you had typed it. The seconds are counted in the sound already transcribed: noises do not put it off, and a transcription that is late does not cut you short. It needs gladyss v0.8.0 or later; with another voice service, tap to send. People talking around you can keep the recording going: tap to send. A recording stops by itself after 60 seconds. Tapping the microphone also silences what was being said.
- **Hearing**: from then on, each new message of the agent is read out loud, sentence by sentence, as it arrives. Code blocks and tables are never read. A tap on the conversation passes the sentence being said; the car button off stops everything.
- **Headset**: the play/pause button of a Bluetooth headset or car kit does what a tap on the microphone does. A rising sound says the microphone hears you, a falling one that it closed and the message goes, a low one that nothing was sent. While the car mode is on, that button no longer drives your music.
- **The other agents**: when an agent in another terminal fails or starts waiting, a short sentence says so ("golem attend une permission"), between two sentences, never in the middle of one. The agent you talk to is announced too when it waits on a menu, since its menus are not read out; what you say then is not typed, an `enter` could answer the menu, so answer it on the screen. `voice_announce` in the config chooses what is said: `["waiting", "error"]` by default, `"done"` adds the agents that finish, `[]` keeps quiet.
- **Long messages**: in the reading view, a long message has a button that folds it to its first lines. Yours start folded (a compaction summary, a pasted log), the agent's start open.
- **Voices**: with several `voices` set (see [configuration.md](configuration.md)), a button beside the microphone shows the name of the one in use. A tap goes to the other one, or lists them when there are more than two. With several `transcriptions`, the list also chooses the transcription model. With gladyss, a voice that runs on the processor frees the graphics card.
- **Dead zones**: the car mode survives a dropped connection for 5 minutes. When the phone is back, it first says what the other agents did meanwhile, in one sentence, then reads the messages that came. Past 5 minutes nothing is caught up.
- **Talking without network**: the microphone keeps working while the connection is down. The message stays on the phone and leaves by itself when the network is back, once, in the order you said them. The words do not show meanwhile; the phone itself ends the recording after 5 seconds without a voice. In loud, uneven noise it may not tell: press again to close it (60 seconds at most). If the machine had already heard the silence that ends the message, the microphone closes when the network is back and the audio is not sent again. Three falling notes say it is kept, three rising ones that it went. A message the voice service could not transcribe is kept and tried again too. The daemon's log traces each message, without its words. A message older than 10 minutes, or whose app was closed, is dropped.
- **Leaving the app**: iOS stops a web page's sound when it goes to the background or the screen locks, so the car mode only works with the app on screen.

**Codex.** The reading view and car mode use the thread name in the terminal title to find a unique conversation in `$CODEX_HOME/session_index.jsonl` (default `~/.codex`). Keep the thread name in the Codex terminal title and give duplicate threads distinct names. Once Codex saves the conversation, the phone can show its Markdown. Car mode speaks new assistant messages, skipping fenced code and tables. No Claude hook is needed.

**Files.** The reading view shows the files Claude Code sends you (its `SendUserFile` tool), the images Codex generates, and the images, sounds, videos and PDFs of the machine that any agent links to in a message (a markdown link to an absolute path). Images appear by themselves, reduced when they are heavy; a tap opens the file itself, a second one zooms. Sounds and videos are downloaded when you tap them, then play in the page. Other files open through the phone's share sheet. Everything comes over the paired connection, up to 200 MiB per file, and the daemon serves only the files of the conversation on the phone. neonmux keeps no copy: a file deleted from the machine is marked as such.

**Images the agent looks at.** The screenshots and pictures Claude Code, Codex or Gemini's Antigravity CLI open for themselves show as a line of thumbnails under their tool calls; swipe it sideways, tap one to open it. They come from the agent's own transcript (from the copy agy keeps, for Gemini), so you see what the agent saw even when the file was deleted or written over since. The last 60 tool results with images are kept. Those of subagents do not show.

**Gemini.** The conversation of Antigravity CLI (`agy`) is found from the lock file the running process holds in `~/.gemini/antigravity-cli/presence`, and read from its transcript. Car mode reads its messages whole, as for Codex.

**Usage.** In the reading view of Claude Code or Codex, the bottom left corner shows how much of the account's limits is used, in percent: the higher of the 5 hours and the week. A tap opens the detail: context window left, each limit, and when it resets. Codex writes these numbers in its transcript. Claude Code gives them only to its status line, so run `neonmux status-line install` once: it puts neonmux in front of the status line in `~/.claude/settings.json`, keeps the numbers in `~/.claude/neonmux-usage`, and runs your own status line unchanged (`neonmux status-line uninstall` puts it back). Claude Code gives the limits to Pro and Max accounts, after the first answer of a session; with an API key only the context shows. The numbers are the last ones the agent told: what another machine used since does not show.

**Claude speaking for the ear.** Read out loud, a reply written for the screen is long and full of paths. `neonmux voice-hook install` adds a hook to Claude Code's `~/.claude/settings.json` (`UserPromptSubmit`, nothing else is touched; `neonmux voice-hook uninstall` removes it). On each message, the hook asks the daemon whether a phone is in car mode on this terminal; only then does Claude get an instruction: say what matters in plain spoken sentences, put what is meant to be read (code, tables, paths, long explanations) in code blocks, tables, or between a `<!-- details -->` line and a `<!-- /details -->` line. The reading view hides those markers. Everywhere else, and outside neonmux, the hook prints nothing. Without the hook, or for a Claude started before it was installed, the car mode reads each message only up to its first code block, table, heading or rule, and the phone reminds you of the command.

**The voice service.** Listening and speaking happen on the machine, not on the phone and not in a cloud: the daemon passes the recording to a local voice service and asks it for speech, and only the audio goes through the remote control's connection. neonmux expects [gladyss](https://github.com/ThiraSoft/gladyss) by default (French voice, Kyutai models run by golem on the CPU), installed with its `install.sh`; any service with OpenAI's audio routes works too (`voice_provider`, see [configuration.md](configuration.md)), at the cost of the text appearing only once you stop speaking. Transcription needs the `stt-1b-en_fr` model, downloaded once and given to gladyss, as its README explains. The address is `voice_url` (below). Without the service, the car mode still keeps the screen on and the text big, and says "Voice unavailable".

## Configuration

In `~/.config/neonmux/config.json`:

| Key | Default | |
|---|---|---|
| `remote` | `false` | `true` turns remote control on every time the daemon starts |
| `remote_idle_off` | `30` | minutes without a phone connected before it turns off (`0` = never; the old `"30m"` string form still works) |
| `remote_port` | `8007` | the UDP port of WebTransport |
| `remote_page_port` | `8006` | the local port of the page, on 127.0.0.1; `tailscale serve` publishes it 1000 above (9006) |
| `voice_url` | `http://127.0.0.1:8420` | the voice service of the car mode (gladyss) |
| `voice_provider` and the other `voice_` keys | `gladyss` | another service, a model, a voice: see [configuration.md](configuration.md) |

These keys are read when the daemon starts (`neonmux restart-server` applies a change). With `"remote": true`, you will likely want `"remote_idle_off": 0` too, so the phone always finds the machine. Pairing always stays a gesture in front of the machine.

## Commands

```sh
neonmux remote on               # start listening
neonmux remote off              # stop, and cut the phones connected
neonmux remote status           # state, addresses, tailscale serve command, phones, recent connections
neonmux remote revoke iPhone    # unpair a phone, by name or by the id from status
neonmux status-line install     # show Claude's usage in the reading view (status-line uninstall removes it)
neonmux voice-hook install      # let Claude speak for the car mode (voice-hook uninstall removes it)
```

## Limits

- iPhone only, with a recent iOS: the app relies on Safari's WebTransport with pinned certificates.
- At most 4 phones connected at once.
- Quick replies read the screen: an agent's question with no numbered menu or `(y/n)` on screen gets no buttons.
- A terminal whose screen does not fit in one 1 MiB frame (a very large terminal full of colors) cannot be shown, and the app says so.
- A hot restart of the daemon (`neonmux restart`) cuts the phones: they reconnect with Face ID, since the resume keys live in the daemon's memory only.
