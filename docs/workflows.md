# Workflows

A workflow says how the videos in a library are converted. Each library uses one workflow. Every workflow has the
same three steps, always in this order:

1. **Video**: the format, the quality and where the encoding runs.
2. **Audio**: the audio tracks and the subtitles.
3. **Save the result**: the file type, where the new file goes and its name.

You can't add, remove or reorder steps. You change what each step does.

Every new file is checked before it is kept: it must play and must not be broken. A file that fails the checks is
never saved, and the original stays as it was. A new file that is not smaller is not kept either, unless you choose
**Replace anyway** (see [Replacing the original](#replacing-the-original)).

![The Workflows list](images/workflows.png)

## The Workflows list

Open **Workflows** in the menu. The list shows:

| Column | What it shows |
|---|---|
| **Name** | The workflow's name and description. |
| **Used by** | The libraries that use it, or "not used". |
| **Last changed** | When it was last saved. |
| **State** | **Published**, **Draft**, or the number of problems. |

Type in **Filter workflows** to find a workflow by name or description. Click a row to open it in the editor.

The **⋯** button on each row has:

- **Edit** opens the editor.
- **Duplicate** makes a copy.
- **Export** downloads the workflow as a `.json` file.
- **Delete** removes it after you confirm. This can't be undone. A workflow that a library uses can't be deleted;
  pick another workflow for that library first.

**Import** at the top of the page reads a `.json` file made by **Export** and opens it in the editor.

## Making a new workflow

1. On **Workflows**, press **New workflow**.
2. Pick a starting point:
   - **Shrink videos** converts each video to a smaller HEVC file. It uses quality 3, uses a graphics card when a
     worker has one (and the processor when not), copies the audio as it is, and saves an MKV next to the original
     with `-shrunk` added to its name.
   - **Blank** opens the editor with the default settings.
3. Press **Start**. The editor opens. Nothing is saved until you press **Save as a draft** or **Publish**.

## The editor

![The workflow editor with its three steps](images/workflow-editor.png)

At the top of the editor:

- The workflow's name, with a pill: **No problems**, or for example **2 problems · Show**. Press the pill to list the
  problems.
- **Try on one file** runs the workflow on one file without keeping anything (see [Trying a workflow](#trying-a-workflow-on-one-file)).
- **Save as a draft** keeps your changes. A dot on the button means there are unsaved changes.
- **Publish** makes the workflow live. It is greyed while there are problems.

**Flow settings** holds the workflow's **Name** and **Description**.

Below are the three steps. **Video** is open when the editor opens; click another step to open it. A closed step shows a one-line summary, for example
"HEVC · quality 3 · graphics card automatic". Inside a step, **Next: Audio** and **Next: Save the result** move on,
**Back** (from the second step on) goes back, and the last step has **Done**.

### Draft and publish

A workflow has a published version and a draft:

- **Save as a draft** stores your changes but does not change what the libraries do. They keep using the published
  version.
- **Publish** makes your changes the version the libraries use. After you publish, the page says:
  "Files in ... are looked at again at the next scan; Scan again on Libraries does it now."

The editor checks your settings as you change them, about a third of a second after each change. The check decides
which choices are greyed out and what the problems are.

### Trying a workflow on one file

Press **Try on one file**, type the full path of a video, for example `/media/Movies/film.mkv`, and press **Try**.

- The file must be inside one of your libraries.
- The try encodes a 60-second sample of the file. A file of 3 minutes or less is used whole.
- It takes about a minute. Press **Stop** to stop it.
- It shows one line per step, then the size it would reach. Nothing is kept and the original is not touched.
- A workflow with problems can't be tried. Fix the problems first.

## Step 1: Video

![The Video step with Advanced open](images/workflow-video.png)

The Video step converts the picture. If a file is already in the chosen format and meets every target you set
(picture size, frame rate, colour depth, HDR, bitrate), its picture is left as it is.

### The main settings

**Format**

| Choice | What it means |
|---|---|
| **HEVC** (default) | Small files that play on most TVs and phones since 2016. |
| **H.264** | Plays everywhere, but the files are bigger. |
| **AV1** | The smallest files, but slow to encode. |

H.264 is not used for HDR files. An HDR file with **H.264** and **HDR** set to **Keep** stops with "H.264 isn't used
for HDR, because few devices play it. Pick HEVC, or choose Convert to SDR."

If no worker has the encoder for a format, that format is greyed out and says which encoder is missing.

**Quality**

A slider from 1 to 5. The default is 3.

| Position | Name |
|---|---|
| 1 | **Smallest file** |
| 2 | **Smaller** |
| 3 | **Balanced** |
| 4 | **Better quality** |
| 5 | **Best quality** |

The label shows the position and its name, for example **Quality · 3 · Balanced**. The line under the slider shows
the number the encoder gets for that position. For the encoder, a lower number means a better picture and a bigger
file. The number moves one step at 2160p and at 720p and below. For HEVC and AV1, when a worker has a graphics card,
the line also shows the card's own number.

When **Bitrate** in Advanced is set to a bitrate, the slider is greyed and says "Not used: Advanced sets a bitrate
instead."

**Graphics card**

| Choice | What it means |
|---|---|
| **Automatic** (default) | The video is made on a graphics card when the worker has one. |
| **Off** | The video is always made on the processor. |

The hint under it says "Made on the graphics card when a worker has one."

When no worker has a graphics card, **Automatic** can still be picked: it uses a card as soon as a worker has one. The
hint then says "No worker has a graphics card.", and the choice says what happens today: **Automatic (the processor
for now)**, or **Automatic (files stop until a worker has a card)** when **If the graphics card can't do it** is
**Stop and tell me**. With the processor, the job's log says why the card wasn't used.

See [Graphics cards](hardware.md) for the cards that work and how to set them up, and [Workers](workers.md) for
adding machines.

**If the graphics card can't do it**

What happens when no card can take the file, or the card's encoder fails on it:

| Choice | What it means |
|---|---|
| **Use the processor** (default) | The file is converted on the processor instead. The log says why the card wasn't used. |
| **Stop and tell me** | The job fails and says "Change the step to use the processor, or retry it from Jobs." |

This setting is greyed when **Graphics card** is **Off**.

### Advanced

Open **Advanced** for picture size, bitrate, speed, frame rate, bit depth and HDR. **Back to the defaults** resets
every Advanced setting.

**Picture size**

**Same as the source** (default), **2160p**, **1080p**, **720p**, **480p** or **Custom (width × height)**. A picture is
never made bigger than the source, and its shape is kept. **Custom** shows a width and a height box, each from 16 to
7680 pixels.

**Bitrate**

| Choice | What it means |
|---|---|
| **Quality (the slider)** (default) | The Quality slider decides the size. |
| **Variable bitrate** | The bitrate moves around an average, up to a ceiling. |
| **Constant bitrate** | The bitrate stays at one number. |

A bitrate replaces the Quality slider. **Variable bitrate** doesn't work with AV1 yet; it is greyed for AV1.

When you pick a bitrate, more settings appear:

- **Bitrate level**: **Low**, **Medium** (default), **High** or **Custom**. The hint shows the recommended range for
  the picture size and format. More is used for HDR (+25%) and for 48 fps and above (+40%), and never more than the
  source has.
- **Average Mb/s** (with **Variable bitrate**) or **Bitrate Mb/s** (with **Constant bitrate**), from 0.1 to 1000.
  Typing a number here switches the level to **Custom**. **Custom** with no number is a problem.
- **At most Mb/s** (only with **Variable bitrate**), from 0.1 to 1000. It is filled in from the level (1.5 times the
  level's average). It does not follow an average you type, so change it yourself when you do.
- **Two passes** (only with **Variable bitrate**), off by default. The hint says: "Slower, but the size stays closer
  to the average. An Intel or AMD card makes one pass."

**What Two passes really does**

It depends on which encoder converts the file:

| Encoder | Passes |
|---|---|
| Processor, H.264 or HEVC (x264, x265) | Two real passes. The first pass measures the whole video, the second writes the file. A job shows "Pass 1 of 2", then "Pass 2 of 2". |
| NVIDIA card (NVENC) | The card makes its two passes inside one run. The job shows no pass count. |
| Intel card (Quick Sync) or a card through VA-API, which includes AMD cards | One pass only. The job's log says "The card's ... encoder has no second pass, so this file was encoded in one pass". |

**Speed**

**Faster**, **Balanced** (default) or **Slower and smaller**.

**Frame rate**

A number from 1 to 240. Left empty, each file keeps its own frame rate. A lower number than the source's makes the
file convert even if it is already in the chosen format.

**Colour depth**

**Same as the source** (default), **8-bit** or **10-bit**. **10-bit** is greyed for H.264: "10-bit H.264 plays on few
devices, so it isn't offered. Pick HEVC or AV1 for 10-bit."

**HDR**

| Choice | What it means |
|---|---|
| **Keep** (default) | HDR stays HDR. |
| **Convert to SDR** | HDR files are tone-mapped to SDR. |
| **Leave HDR files alone** | HDR files are not converted at all, whatever their format. |

Dolby Vision profiles 7 and 8 are converted as their HDR10 base. Dolby Vision files of any other profile have no
HDR10 base and are skipped.

**Dolby Vision**

The **Keep Dolby Vision** box can only be ticked with HEVC. Keeping the Dolby Vision layer is not possible with the
ffmpeg this app uses, so ticking it changes nothing today: files are still converted as described above.

## Step 2: Audio

The Audio step chooses which audio tracks are kept and how they are converted. It also holds the subtitle choices.

**Format**

**AAC**, **Opus** or **Same as the source** (default). **Same as the source** copies each track as it is. A copied
track can't be changed, so with **Same as the source** the channel, bitrate, sample rate, loudness and stereo
settings must stay at their defaults, unless **Codec** in Advanced picks a format. **Codec** set to **Copy the original**
copies too, so the same rule applies.

**Channels**

**Stereo**, **Same as the source** (default), **Mono** or **5.1**. This is a most, never an upmix: 5.1 can't be made
from stereo or mono. Files with stereo or mono sound keep the channels they have; only files with 5.1 or more come
out as 5.1.

**Languages**

**Keep every language** is on by default. Turn it off to show **Keep these languages** and pick languages.

- Other tracks are removed. If no track matches, the main track stays.
- **Original language** keeps the film's own language, whatever it is.
- With none picked, your own languages are kept. You set those in **My languages** in **Settings › General**.

### Audio: Advanced

| Setting | Choices or range | Notes |
|---|---|---|
| **Codec** | **As picked above** (default), **AAC**, **Opus**, **AC-3**, **E-AC-3**, **FLAC**, **Copy the original** | Replaces **Format** when it is set. |
| **Bitrate (kb/s)** | 8 to 1536 | Empty uses the codec's default. Needs a format: with **Same as the source**, any number is a problem. |
| **Bitrate is for** | **Each channel** (default), **The whole track** | Shown once a bitrate is typed. |
| **Sample rate** | 8000 to 192000 Hz | Left empty, each file keeps its own sample rate. |
| **Making stereo from surround** | **Clear speech**, **Plain mix** (default), **Dolby Pro Logic II** | Used when surround is made into stereo. |
| **Loudness** | **Even out loudness** box, off by default | |
| **Commentary tracks** | **Keep** (default), **Drop** | |
| **Default track** | **As in the file** (default), **Original language**, **Unknown**, or a language | The track players pick first. |
| **Original track** | **Keep the original track as well** box, off by default | Not built yet: ticking it is a problem that blocks publishing. |

### Subtitles

| Choice | What it means |
|---|---|
| **Keep all** (default) | Every subtitle is kept. |
| **Keep my languages** | Only the subtitles in the languages picked in **Subtitle languages** are kept. With none picked, the same languages as the audio are kept. A subtitle with no language is kept. |
| **Text only** | Only text subtitles are kept; picture subtitles are dropped. Some TVs can't show picture subtitles. |
| **Make SRT files** | Text subtitles in your languages are saved as `.srt` files next to the new video, for example `Film.eng.srt`. Other subtitles stay inside the video. |

With **Make SRT files**, a forced subtitle gets `.forced` and a subtitle for the deaf and hard of hearing gets `.sdh`
in its name. If a subtitle file with the same name is already there, the job stops and nothing is changed: move or
rename that file, then press **Retry**.

## Step 3: Save the result

**File type**

| Choice | What it means |
|---|---|
| **MKV** (default) | Holds every track and subtitle. |
| **MP4** | Plays on more devices, but drops some subtitles. Can't hold Opus audio. |
| **WebM** | Needs AV1 video and Opus audio. |
| **Keep the same** | The same file type as the original. |

A file type that can't hold the video or audio you picked is greyed, and the hint says what to change.

**Where the result goes**

| Choice | What it means |
|---|---|
| **Next to the original** (default) | The new file is saved in the same folder. The original is not touched, so no space is freed: the job says, for example, "41% smaller · original left in place". |
| **Replace the original** | The new file takes the original's place, and the original goes to the trash. Only this choice frees space, and only these jobs count in **Freed**. |
| **A different folder** | Not available yet. Saving to a different folder comes in a later update. |

**Add to the file name**

Text added after a hyphen: with `small`, `media.mp4` becomes `media-small.mp4`. Empty keeps the name. With **Next to
the original**, the new file can't take the original's name, so a job stops with "The new file would take the
original's name; add a suffix." if the name and file type would be the same. With **Replace the original**, the text
is not used: the new file takes the original's name.

### Replacing the original

With **Replace the original**:

- The original goes to the trash and is kept there for the days set in **Settings › Processing › Keep originals
  (days)**. The default is 7.
- While any workflow replaces originals, **Keep originals (days)** must be at least 7. If the setting is below 7,
  **Publish** is refused with "Keep originals for at least 7 days in Settings before replacing them." The other way
  round, Settings refuses a number below 7 while a published workflow replaces originals.
- **When the new file is bigger**:
  - **Keep the original** (default): the new file is thrown away and the original stays.
  - **Replace anyway**: the new file is written even when it is bigger. The original still goes to the trash, so you
    can put it back.

## Problems that block publishing

![The editor showing a problem](images/workflow-checks.png)

A problem stops **Publish**. The step with the problem shows a red pill, for example **1 problem**. Press the pill at
the top to list every problem. The Keep originals problem is the exception: it shows only when you press **Publish**.
These are the problems you can meet:

| Problem | How to fix it |
|---|---|
| "10-bit H.264 plays on few devices, so it isn't offered. Pick HEVC or AV1 for 10-bit." | Pick HEVC or AV1, or another colour depth. |
| "Type an average bitrate for Custom, or pick Low, Medium or High." | Type a number in **Average Mb/s** or **Bitrate Mb/s**, or pick a level. |
| "MP4 can't hold Opus audio. Or pick another file type." | Change the audio or the file type. |
| "WebM needs AV1 video. ..." or "WebM needs Opus audio. ..." | Pick AV1 and Opus, or another file type. |
| "Keep originals for at least 7 days in Settings before replacing them." | Raise **Keep originals (days)** in **Settings › Processing**. |
| "Saving to a different folder comes in a later update; for now the new file is saved next to it." | Pick **Next to the original** or **Replace the original**. |
| "The suffix has no characters a file name can keep, so the new file would take the original's name." | Use letters or numbers in **Add to the file name**. |
| "Copying the sound keeps each track's bitrate. Pick a format above to set one." | With audio **Format** **Same as the source** (or Advanced **Codec** **Copy the original**), clear **Bitrate (kb/s)**, or pick a format other than copying. |
| "Copying the sound keeps each track's channels. Pick a format above to change them." | With **Same as the source**, set **Channels** to **Same as the source**, or pick a format. |
| "Copying the sound keeps each track's sample rate. Pick a format above to change it." | Clear **Sample rate**, or pick a format. |
| "Evening out loudness needs a format. Pick one above." | Untick **Even out loudness**, or pick a format. |
| "Making stereo from surround needs a format. Pick one above." | Set **Making stereo from surround** back to **Plain mix**, or pick a format. |
| "Keeping the original track as well is not built yet." | Untick **Keep the original track as well**. |
| A number outside its range | Use a number inside the range shown in this guide. |

Some choices are greyed rather than refused. Hover over a greyed choice, or read the line under the field, to see
why.

## The trash

![Settings, Trash](images/trash.png)

The originals that **Replace the original** removed wait in the trash. Open **Settings › Trash** to see them, newest
first. Each row shows the file, its library, the day it was moved and how many days are left.

- **Put back** asks first, then puts the original back where it was and deletes the converted file.
- After the days set in **Keep originals (days)**, a daily sweep removes the original for good. Only a trash copy
  that is still exactly the recorded original is removed.
- **Keep originals (days)** takes 0 to 365. 0 deletes originals straight away, but only while no workflow replaces
  originals (see above).
- **Settings › Processing** also shows the **Trash folder**. The server sets it; you can't change it on the page.

A job page also shows where the original is. See [Jobs and the dashboard](jobs-and-dashboard.md).
