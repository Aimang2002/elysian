// The monospace face of the design (ADR-0012): JetBrains Mono 400/500/600,
// latin subset, bundled by Vite so no font is loaded from elsewhere (CSP).
// Text uses the system fonts and is not bundled. The @font-face rules are in
// fonts.css, which points at the woff2 files of @fontsource/jetbrains-mono.
import './fonts.css'
