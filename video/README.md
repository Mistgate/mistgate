# Videos of Mistgate

Short films of the real admin and the person's page, running on invented data (`mocks.mjs`: nodes de1, fi1, nl1, msk1, sg1;
people alice, bob, carol; documentation addresses and example.com names). Each video is a [HyperFrames](https://github.com/heygen-com/hyperframes)
composition rendered to MP4 in English, Russian and Chinese; the hero also in Persian (right to left) and Turkish.

| Video | File | What it shows |
| --- | --- | --- |
| hero | `hero.html` | the Overview, a node sg1 installed over SSH from the browser (the New node window, its four steps), a profile put on it, alice's page with Singapore |
| link | `link.html` | a new person, carol, her one link and QR code, her own page: Add a device, an app, one tap, her servers |
| health | `health.html` | the open alerts, one opened, the doctor's fix for an oversized journal, the doctor green |
| telegram | `telegram.html` | a new MTProto profile (the wizard) with Fake TLS, on every node and in the groups at once, alice's Telegram proxy links |

## How it is made

1. **Footage** (`record.mjs`, `takes.mjs`): headless Chrome drives the real UI from the Vite dev server with real input
   (eased mouse moves, clicks, typing). Every `/api` call is answered from `mocks.mjs`; any request that would leave the
   machine gets a 404. The page's clock (`vclock.js`: `Date`, timers, animation frames, CSS animations) moves 1/30 s per
   filmed frame, so the footage is smooth and the same on every run. Each take writes PNG frames and a `track.json`
   (cursor, clicks, named moments, rectangles for the camera) to `assets/takes/<take>-<lang>/`.
2. **Edit** (`<video>.html`, `film.js`, `film.css`): the composition plays the takes at chosen speeds, moves a camera over
   them, draws the cursor from the track, and adds one-line captions, the outro and a loop back to the first frame.
   Everything is a function of the time HyperFrames seeks to.
3. **Render** (`make.mjs`, `encode.mjs`): `hyperframes render` makes a master MP4 per language; `encode.mjs` makes the
   delivery files from it.

## Commands

Once, from the repository root:

```sh
npm ci --prefix video
pnpm --dir web install --frozen-lockfile
```

Footage. Run one Vite per `web` folder at a time. The admin (from the repository root, in its own terminal):

```sh
pnpm --dir web exec vite --host 127.0.0.1 --port 5293 --strictPort
```

```sh
cd video
for lang in en ru zh; do for take in hero-admin link-admin health-admin tg-admin; do node record.mjs $take --lang $lang; done; done
for lang in fa tr; do node record.mjs hero-admin --lang $lang; done
```

Then stop it and start the person's page instead:

```sh
pnpm --dir web exec vite -c vite.sub.config.ts --host 127.0.0.1 --port 5294 --strictPort
```

```sh
cd video
for lang in en ru zh; do for take in hero-phone link-phone tg-phone; do node record.mjs $take --lang $lang; done; done
for lang in fa tr; do node record.mjs hero-phone --lang $lang; done
```

Render and encode (the masters go to `video/out/`, the delivery files to `$VIDEO_OUT`, default `video/out/`):

```sh
cd video
node make.mjs hero en ru zh fa tr
node make.mjs link en ru zh
node make.mjs health en ru zh
node make.mjs telegram en ru zh
```

For each video and language this makes `<name>-<lang>.mp4` (H.264, yuv420p, faststart, two-pass under 8 MB),
`<name>-<lang>.webp` (animated, looping, 1280 px wide or less, under 4 MB), `<name>-poster-<lang>.webp` (the payoff frame)
and `<name>-sheet-<lang>.png` (12 frames). The MP4s in `docs/images/video/` (the site's) are 1280×720, made from the master:
`ffmpeg -i out/<name>-<lang>.master.mp4 -vf scale=1280:-2:flags=lanczos -c:v libx264 -preset slow -crf 24 -pix_fmt yuv420p -movflags +faststart -an ../docs/images/video/<name>-<lang>.mp4`;
the WebP and the poster are copied there as they are.

Stills of a composition without a render, to check a cut: `node stills.mjs hero.html en <dir> 3.5,12,24.4`.
HyperFrames' own preview works too: `npx hyperframes preview`.

## Clips for the README

One command makes one clip: it films, composes and encodes. The admin's Vite must run (as above, port 5293), ffmpeg must
be on PATH; `npm ci` is not needed.

```sh
cd video
node loops.mjs addnode                 # ../docs/images/readme/addnode.webp
node loops.mjs addnode health --out /tmp/clips
node loops.mjs health --cut            # the footage is there: only the picture and the WebP again
```

`link` goes on to the person's page, so it needs that page's Vite beside the admin's, with a cache of its own (two servers of
one `web/` folder on one cache break each other):

```sh
pnpm --dir web exec vite -c ../video/vite.sub.config.mjs --host 127.0.0.1 --port 5294 --strictPort
```

| File | |
| --- | --- |
| `loop-takes.mjs` | the stories: what happens in the admin (on `mocks.mjs`), its pace and its camera |
| `loop.html` | the picture: the ground, the window, the camera with half a frame of shutter, the pointer, the dissolve at the end |
| `webp.mjs` | the encoder: only what changed in each frame, rough while it moves, sharp when it rests |
| `loops.mjs` | the command |

All clips are 1200×750 at 30 fps, 8-10 s, under 1.5 MB, English, one file for the dark and the light page of GitHub (the
corners outside the card are transparent). A new clip is a new entry in `loop-takes.mjs`:

- One story, one payoff, no captions. Film a small window: `page(735, …)` for a page (the menu is a rail from 721 px),
  `page(900, …)` where a window needs its desktop form (from 809 px).
- Data: `mocks.mjs`, or the dev kit's own made-up data through `data()` (`updates`); an answer that streams, with `stream()`
  (`assistant`); a refusal of the panel, `{ $error: "already_exists", message }` (`shared443`).
- `still: true` switches "Reveal animation" off, as in Settings: figures do not shuffle on every change.
- A camera about 590 CSS px wide makes 13 px text 9.7 px in a README cell of 460 px. Stay under 740 where something is read.
- Each filmed frame is a frame of the clip. Cut waits with `skip`, run a long animation faster with `speed`, otherwise 1:1.
- A frame in which the whole window moves costs 10-15 kB, a page that changes inside it 5-10 kB, a frame at rest nearly nothing. Three or four moves of the
  camera of 0.5-0.9 s fit; `--log` prints what each frame cost.
- End on the payoff with the pointer where it began on the screen (`seen`); the last 0.3 s dissolve into the first frame.
  Hold it for 1.2 s at least, and keep the pointer off the words that are read.

The footage (PNG frames and `track.json`, some 50-80 MB a clip) stays in `TAKES_OUT/loop-<clip>-en`, a sheet of 12 frames to look
at beside it (`loop-<clip>-en-sheet.png`); delete it when the clip is done.

Three older clips are left, on pages of the docs only: `decoys-sites`, `dns` and `telegram` (`docs/images/readme/<clip>-<dark|light>-en.webp`,
840 px, 10-12 fps). They come from `clips.mjs`, which plays a scene of the admin's dev-kit and takes Chrome's screencast (`node clips.mjs dns`,
`node clips.mjs --probe "<dev-kit url>" 1440 900`). It goes when the last of them is replaced.

### The film at the top (hero)

`hero` in `loop-takes.mjs` is made the same way, per language, and replaces the `hero.html` of the pipeline above: a wider
frame (`frame`), a line over the window for each scene (`caption`), soft cuts (`dissolve`), the mark at the end (`outro`, its
motion is the admin's own `mark-motion.css`). It needs both Vite servers. One command makes the three files of a language in
`docs/images/video/`: `hero-<lang>.webp` (the README, 1600×900, 30 fps, under 4 MB), `hero-<lang>.mp4` (1280×720) and
`hero-poster-<lang>.webp` (1920×1080) for the docs pages of the site.

```sh
cd video
node loops.mjs hero --lang en
```

Chrome is always started with `--headless=old`: the new headless mode opens windows on some systems.

## Settings

| Variable | Default | |
| --- | --- | --- |
| `CHROME` | the usual Chrome path of the platform | the Chrome the takes are filmed in |
| `ADMIN_ORIGIN`, `SUB_ORIGIN` | `http://127.0.0.1:5293`, `:5294` | the two Vite servers |
| `CDP_PORT` | `9381` | a different one per take to film several at once |
| `TAKES_OUT` | `video/assets/takes` | where the frames of a take go (try a take elsewhere without touching the footage the compositions use) |
| `DPR` | the take's own (2) | the device pixel ratio of the footage; `DPR=1` makes a quick, soft try of a take |
| `VIDEO_OUT` | `video/out` | where the delivery files go |

`make.mjs` runs HyperFrames with its telemetry, update check and installs switched off. HyperFrames is pinned in
`package.json`; Onest and Vazirmatn (SIL OFL, `assets/fonts/`) and the mark (`assets/brand/`) are copies of the panel's own.

To change a video: the action is in `takes.mjs` (record again), the data in `mocks.mjs`, the speed, camera and captions
in the video's HTML (render again).
