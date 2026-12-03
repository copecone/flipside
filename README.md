# flipside

**flipside** is a lightweight, vendor-neutral Linux CUPS **in-place manual duplex wrapper backend** and CLI written in pure Go (zero external Go dependencies).

Instead of creating duplicate virtual printer queues (e.g., `MyPrinter` + `MyPrinter_Duplex`), `flipside` wraps an existing simplex-only CUPS printer **in-place under its original queue name**. Single-sided jobs pass straight through with zero popups, while two-sided jobs split odd/even pages, prompt you in your active Wayland or X11 session to flip and reload the paper stack, and forward both passes through the printer's original PPD and CUPS backend—preserving all native printer options, ink/toner levels, and warnings.

## Features

- **In-place wrapping (1 queue, original name)** — Keeps your printer's existing name, paper sizes, color modes, media types, borderless settings, and ink-level reporting (`ATTR: marker-levels=...`).
- **Multi-printer isolation** — Each wrapped printer stores its own backup and metadata under `/etc/flipside/<printer>/` and carries its own `flipside://<printer>?...` Device URI. Auto-duplex or unwrapped printers are completely untouched.
- **No background daemon** — Runs strictly on-demand when invoked by CUPS.
- **Correct odd-page alignment** — Automatically pads a blank back page in the exact position required by `--even-order` (`reverse` prepends blank so the top sheet stays blank; `normal` appends blank so sheets stay collated).
- **1-page short-circuit** — Single-page documents sent with duplex enabled print immediately without a popup.
- **Wayland & X11 session aware** — Detects the printing user's graphical session (`WAYLAND_DISPLAY`, `DISPLAY`, `XDG_RUNTIME_DIR`, `DBUS_SESSION_BUS_ADDRESS`) and drops privileges (`root` → printing user) before launching `kdialog` or `zenity`.
- **Visual flip guide & localization (i18n)** — Displays an embedded 3-step paper-flip illustration (`kdialog` inline PNG / `zenity` Pango diagram) localized automatically from the user's desktop locale (`en`, `ko`, `ja`).
- **Clean cancellation & signal handling** — Clicking Cancel exits cleanly (`0`) so CUPS never pauses the queue. `SIGTERM`/`SIGINT` terminates child process groups immediately and cleans up private `0700` temp directories.
- **Pure Go stdlib** — Build and test with plain `go build` and `go test`.

## Architecture

```
Application (LibreOffice, Firefox, lp, ...)
  │  PDF + options (e.g., sides=two-sided-long-edge, ColorModel=RGB)
  ▼
CUPS pdftopdf (uses patched PPD: *OpenUI *Duplex, *cupsManualCopies: true)
  │  application/vnd.cups-pdf
  ▼
/usr/lib/cups/backend/flipside  (root:root 0700)
  ├── One-sided or 1-page doc ──────────────────────────┐
  │                                                     │
  └── Two-sided (>= 2 pages)                            │
        ├── 1. qpdf splits into odd.pdf & even.pdf      │
        │      (blank padding + reverse + 0°/180° rot)  │
        ├── 2. Pass 1: odd.pdf ─────────────────────────┤
        ├── 3. Drop privs -> kdialog / zenity confirm   │
        └── 4. Pass 2: even.pdf (if confirmed) ─────────┤
                                                        ▼
                                  cupsfilter (original backed-up PPD -> final MIME)
                                                        │
                                                        ▼
                                  /usr/lib/cups/backend/<orig-scheme>
                                  (stderr passthrough keeps ink levels & warnings)
```

When you run `sudo flipside wrap <printer>`:
1. Your printer's original Device URI and `/etc/cups/ppd/<printer>.ppd` are backed up to `/etc/flipside/<printer>/`.
2. The original PPD's `*cupsFilter` / `*cupsFilter2` rules are analyzed to detect the final output MIME type (`image/pwg-raster`, `image/urf`, `application/vnd.cups-raster`, `application/postscript`, `application/pdf`, etc.).
3. A patched PPD is applied via `lpadmin` that preserves every original printer option while injecting `*OpenUI *Duplex`, `*cupsManualCopies: true`, `*cupsBackSide: Normal`, and `*cupsFilter2: "application/vnd.cups-pdf application/vnd.cups-pdf 0 -"`.
4. Running `sudo flipside unwrap <printer>` restores the original URI and original PPD verbatim and removes `/etc/flipside/<printer>/`.

## Requirements

- **Go** 1.22+ (to build from source)
- **CUPS** (`cupsfilter`, `lpadmin`, `lpstat`)
- **`qpdf`** (PDF page counting, splitting, reversing, rotating)
- **`kdialog`** (KDE) or **`zenity`** (GNOME/GTK fallback)

Example package installation:

```bash
# Arch Linux
sudo pacman -S qpdf cups kdialog   # or zenity

# Debian / Ubuntu
sudo apt install qpdf cups kdialog # or zenity

# Fedora
sudo dnf install qpdf cups kdialog # or zenity
```

## Installation

```bash
git clone https://github.com/copecone/flipside.git
cd flipside
go build ./cmd/flipside
sudo ./flipside install
```

`sudo ./flipside install` atomically installs **two separate regular file copies** (not a symlink, because CUPS requires the backend file itself to be `root:root 0700` to execute as `root`):

- `/usr/local/bin/flipside` (`root:root`, `0755`)
- `/usr/lib/cups/backend/flipside` (`root:root`, `0700`)

Verify your environment with:

```bash
flipside doctor
```

### Uninstallation

```bash
# Refuses if wrapped printers still exist
sudo flipside uninstall

# Or automatically unwrap all wrapped printers before removing binaries
sudo flipside uninstall --unwrap-all
```

## Usage

### Wrap a printer in-place

```bash
sudo flipside wrap <printer> \
  [--even-order=normal|reverse] \
  [--long-rotate=0|180] \
  [--short-rotate=0|180] \
  [--mime=<override>] \
  [--force]
```

Example:

```bash
sudo flipside wrap My_Inkjet --even-order=reverse --long-rotate=0 --short-rotate=180
```

To update duplex orientation options on an already-wrapped printer **without overwriting its original URI/PPD backup**, pass `--force`:

```bash
sudo flipside wrap My_Inkjet --even-order=normal --long-rotate=180 --short-rotate=0 --force
```

### Inspect wrapped printers

```bash
flipside list
```

### Restore a printer to its original state

```bash
sudo flipside unwrap My_Inkjet
```

### Generate a calibration test PDF

```bash
flipside test-pdf                     # creates 4-page flipside-test.pdf
flipside test-pdf --pages=3 cal3.pdf  # creates 3-page PDF (also verifies odd-page blank padding)
```

### Preview the localized visual flip-guide dialog

```bash
flipside preview-dialog --even-order=reverse --binding=long --odd-pages
flipside preview-dialog --lang=ko --even-order=reverse --binding=short --rotate=180
```

## Recommended Settings & Calibration Guide

Paper feed paths differ between printer designs, so choose a starting preset based on how your printer outputs pages:

| Printer Type | Paper Path & Output Orientation | Recommended Starting Preset |
|---|---|---|
| **Rear-tray Inkjet** (e.g., Canon PIXMA/G-series, Epson EcoTank) | **Face-up** output; flipping stack over puts Page 1 facing the front pickup roller | `--even-order=normal --long-rotate=0 --short-rotate=180` |
| **Front-cassette Laser / Inkjet** (e.g., Brother HL, HP LaserJet) | **Face-down** output; reloading without reversing feeds last sheet first (or toggle if flipped) | `--even-order=reverse --long-rotate=0 --short-rotate=180` |

> **Tip:** Some rear-tray inkjets and front-cassette lasers flip the sheet 180° inside the feed path. If your back pages come out upside down, swap `0` and `180` for that binding mode.

### 1-Minute Calibration Steps

1. Generate the calibration PDF:
   ```bash
   flipside test-pdf flipside-test.pdf
   ```
2. Print it with **Long-Edge** binding:
   ```bash
   lp -d <printer> -o sides=two-sided-long-edge flipside-test.pdf
   ```
3. When the popup appears, take the printed stack from the output tray, flip it as a whole block (without shuffling individual sheets), reinsert it into the input tray, and click **Print Even Pages**.
4. Inspect Sheet 1 (front is `PAGE 1`):
   - **Opposite side is `PAGE 4` instead of `PAGE 2`?** → Toggle `--even-order` (`reverse` ↔ `normal`).
   - **`TOP` arrow on `PAGE 2` points opposite to `PAGE 1`?** → Toggle `--long-rotate` (`0` ↔ `180`).
5. Apply any adjustments with `--force`, then verify **Short-Edge** binding:
   ```bash
   lp -d <printer> -o sides=two-sided-short-edge flipside-test.pdf
   ```
   - For short-edge (flip-up notepad) binding, `PAGE 2`'s `TOP` arrow should be upside-down relative to `PAGE 1`. If not, toggle `--short-rotate` (`0` ↔ `180`).
6. Optionally verify odd-page blank padding with a 3-page test:
   ```bash
   flipside test-pdf --pages=3 cal3.pdf
   lp -d <printer> -o sides=two-sided-long-edge cal3.pdf
   ```
   Sheet 1 should have `PAGE 1` / `PAGE 2`, and Sheet 2 should have `PAGE 3` / **BLANK**.

## Security Model

- **No shell execution**: Every external process (`qpdf`, `cupsfilter`, `lpadmin`, `lpstat`, `kdialog`, `zenity`, and the wrapped CUPS backend) is executed directly via `exec.Command(bin, args...)`.
- **Strict input whitelists**: Printer queue names, Linux usernames, backend URI schemes, MIME types, and rotation/order options are validated before path construction or process execution. Recursive `flipside://` wrapping is explicitly blocked.
- **Privilege drop for GUI prompts**: Although CUPS runs the `0700` backend as `root`, `kdialog`/`zenity` always runs with `syscall.Credential` dropped to the printing user's UID, GID, and supplementary groups with a minimal, sanitized environment.
- **Isolated temporary files**: Per-job scratch files live inside a `0700` temp directory that is always removed on normal completion, cancel, or `SIGTERM`/`SIGINT`.

## Development & Testing

All unit tests run without a physical printer or root privileges:

```bash
go test -v -race ./...
go vet ./...
go build ./cmd/flipside
```

## License

MIT License — see [LICENSE](LICENSE).
