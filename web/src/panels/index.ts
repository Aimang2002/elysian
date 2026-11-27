// Built-in detail panels (overview 14.3). A provider's panel is chosen by
// its kind through the registry; pages never branch on the provider.
import DockerPanel from './DockerPanel.vue'
import SystemdPanel from './SystemdPanel.vue'
import { panelFor, registerPanel } from './registry'

registerPanel('docker', DockerPanel)
registerPanel('systemd', SystemdPanel)

export { panelFor, registerPanel }
