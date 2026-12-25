# FM Radio for cliamp

Listen to FM radio and NOAA weather radio in cliamp with an RTL-SDR USB adapter.

A cliamp plugin has no access to USB devices. Thus there are 2 parts:

| Part | Purpose |
|---|---|
| `fm/` | The cliamp plugin: station lists, keys, commands |
| `helper/` | `cliamp-fm`: reads the adapter and sends sound to `127.0.0.1:8697` |

The plugin starts `cliamp-fm`. `cliamp-fm` releases the adapter when you stop the radio, and stops after 10 minutes without work.

## Install

You need cliamp 3.1, the `rtl-sdr` package and Go 1.26 or later to build.

1. Clone this repository and run `./build.sh`. It puts `cliamp-fm` in `~/.local/bin` and makes `fm/fm.wasm`.
2. Add these lines to `~/.config/cliamp/config.toml`. If `[plugins]` exists, add only the 2 settings to it:

   ```toml
   [plugins]
   allowed_binaries = "cliamp-fm"
   allowed_private_addresses = ["127.0.0.1:8697"]
   ```

3. Run `cliamp plugins install jlynch80/cliamp-plugin-fm` and approve the permissions. To use your own build, run `cliamp plugins install fm.wasm`. For an update of your own build, first run `cliamp plugins remove fm`.
4. Restart cliamp. Open it with `cliamp --provider fm`.

## Use

- **Scan for stations** finds the stations in approximately 12 seconds. It stops the radio.
- `Ctrl+F` finds a station by name or plays a frequency, for example `101.1`.
- `Alt+Up` and `Alt+Down` change the frequency. Use them in the playlist view.
- The sound is stereo if the station sends stereo. A weak station changes smoothly toward mono, because stereo has more noise.
- The line below the station name shows the signal strength and the stereo width, for example `14 DB STEREO 70%` or `6 DB MONO`.
- `Alt+Left` and `Alt+Right` move 15 seconds back and forward in the live radio. They do not work in the source list.
- `Alt+S` starts and stops a recording. It does not work in the source list.
- A weak station automatically gets a narrower filter, which reduces the noise. The filter follows the volume, because loud music needs a wide channel.
- The song text and the station name come from the radio signal (RDS). A weak station needs more time.

| Command | Effect |
|---|---|
| `cliamp plugins call fm tune 96.9` | Play a frequency |
| `cliamp plugins call fm add 96.9 My Station` | Save a station. A scan does not remove it. |
| `cliamp plugins call fm name 96.9 My Station` | Change the name |
| `cliamp plugins call fm swap 96.9` | Reverse the title and the artist |
| `cliamp plugins call fm signal` | Show the signal strength in dB. Use it to position the antenna. |
| `cliamp plugins call fm rewind 60` | Go back 60 seconds |
| `cliamp plugins call fm forward 60` | Go forward 60 seconds |
| `cliamp plugins call fm live` | Go to the live sound |
| `cliamp plugins call fm record` | Start or stop a recording |
| `cliamp plugins call fm record 60` | Record for 60 minutes |
| `cliamp plugins call fm alerts on` | Interrupt the music for weather warnings |
| `cliamp plugins call fm alerts notify` | Show the alerts, but do not interrupt the music |
| `cliamp plugins call fm alerts off` | Stop the weather alerts |
| `cliamp plugins call fm alerts` | Show the state and the last alerts |
| `cliamp plugins call fm alerts test` | Test the alerts for 15 seconds |
| `cliamp plugins call fm remove 96.9` | Remove a station |
| `cliamp plugins call fm stations` | List the stations |

## Settings

Run `cliamp setup plugins.fm`, or add the settings to `~/.config/cliamp/config.toml`:

```toml
[plugins.fm]
stereo = "auto" # auto, on (always full stereo) or off (mono)
gain = "49.6"   # tuner gain in dB
recordings = "~/Music/FM Radio"
weather = "162.4" # NOAA channel, from 162.4 to 162.55
counties = ""     # for alerts, for example "048001, 048003". Empty: all
```

A change of `gain` or `recordings` needs a restart of the helper: close cliamp and run `pkill cliamp-fm`.

## Pause and rewind

The helper keeps the last 30 minutes of the station. You can pause the radio and continue later, or go back. The now-playing line shows how far you are behind the live sound, for example `-1:25 STEREO`.

- A change of station or a stop deletes the old sound.
- The adapter stays in use during a pause, for a maximum of 30 minutes. A stop makes it free.
- The sound is in a temporary file in `~/.cache/cliamp-fm`, with a maximum of 350 MB. Without sufficient disk space, the helper keeps 1 minute in memory.

## Band display

The plugin has a visualizer that shows the complete FM band. Press `Ctrl+V` and select **FM Radio**, or start with `cliamp --visualizer "FM Radio"`. Press `V` for the full screen.

```text
                         KFMT 94.5
                             ▇▁                    ▂
                  ▄          ██         ▁          █▄                    ▆
         ▆        █▆         ██         █▃         ██       ▃            ██
   ▁▁▂▁▁▃██▁▁▂▁▂▃▁██▂▂▂▂▁▂▁▂▁██▁▂▂▂▂▃▁▃▁██▂▂▂▁▃▁▁▁▃██▃▂▁▂▁▂▁█▅▂▃▁▁▂▂▃▂▂▁▂██▁▁▂▁▂▃▁▃
    88      90      92     94      96      98      100     102     104     106
```

- The current station is yellow, your other stations are green, and the rest of the band is gray.
- The levels come from the last scan, so scan one time first. The part from 0.15 MHz below to 0.6 MHz above the current station is live, because the adapter receives only this part during play.
- A tall bar is a strong station. A new scan updates the complete band.

## Weather alerts

**Warning: do not use this as your only source of alerts.** A weak signal, a closed cliamp or an adapter with other work stops it. Also use a weather radio or the alerts on your phone.

NOAA stations send a digital message (SAME) before each alert. The helper reads it from the radio signal, without the internet. Switch the alerts on with `cliamp plugins call fm alerts on`. cliamp keeps this setting.

- A warning shows a message and a desktop notification. It also changes your music to the weather radio, and then continues your music at the same position.
- A watch or a statement shows a message and a notification only. A test of the station shows a message only.
- If no music plays, cliamp shows the message and the notification, but makes no sound.
- cliamp must be open. The adapter then stays on the weather channel, and other programs cannot use it.
- **There are no alerts while you listen to FM,** because the adapter receives only 1 channel. The watch continues approximately 10 seconds after you stop FM.
- To get alerts for your county only, find its code on [weather.gov/nwr/counties](https://www.weather.gov/nwr/counties) and set `counties`.
- To check the reception, play the weather channel and look at the signal. The alerts need approximately 4 dB. Most stations send a weekly test, usually on Wednesday.

## Recordings

A recording always has the live sound, also when you listen to old sound.

The files go to `~/Music/FM Radio`. They are MP3 files if `ffmpeg` is installed, and WAV files if not. The now-playing line shows `REC` during a recording.

- A pause, a stop or the end of cliamp does not stop a recording. Use `Alt+S` or the command.
- A change of station completes the file.
- A recording stops after 3 hours, or if the disk has less than 500 MB free.

### Song list

If the station sends song texts, the recording gets a text file with the same name:

```text
   0:00  First Artist - First Song
   3:42  Second Artist - Second Song
1:02:05  Third Artist - Third Song
```

- The times are not exact, because a station sends the text some seconds before or after the song starts.
- A slogan or an advertisement can also be in the list. A text that stays for less than 10 seconds is not.
- A text that comes back in less than 10 minutes does not get a second line.
- A recording without song texts, such as weather radio, has no list.

## Signal strength

The value is the ratio of the station to the noise. The volume of the music and the gain do not change it.

| Signal | Meaning |
|---|---|
| Less than 2 dB | No signal |
| 2 to 7 dB | Very weak: noise and interruptions |
| 7 to 11 dB | Weak |
| 11 to 16 dB | Fair |
| 16 to 22 dB | Good |
| More than 22 dB | Very good |

To position the antenna, play a station, run `watch -n 1 cliamp plugins call fm signal`, and move the antenna slowly.

## Limits

- The channels and the sound correction are for the USA.
- Weather radio is mono.
- Only 1 program can use the adapter at a time.

## Test

Run `go test ./...` in `helper/` and in `fm/`. The tests make their own radio signal, so they do not need the adapter.

## License

MIT. See `LICENSE`.

## Credits

`fm/sdk/` is the Go plugin SDK from [cliamp](https://github.com/bjarneo/cliamp) (MIT license, see `fm/sdk/LICENSE`).
