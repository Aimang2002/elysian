// Detail-page panel registry (overview 14.3). A provider that needs its own
// detail panel registers a component under its kind; everything else uses
// the generic panel. Lookup is data-driven: no component branches on the
// provider type.
import type { Component } from 'vue'

import GenericPanel from './GenericPanel.vue'

const panels = new Map<string, Component>()

export function registerPanel(providerKind: string, component: Component): void {
  panels.set(providerKind, component)
}

export function panelFor(providerKind: string): Component {
  return panels.get(providerKind) ?? GenericPanel
}
