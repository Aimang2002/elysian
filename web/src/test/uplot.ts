// A stand-in for uPlot in tests that mount real pages: uPlot draws on a
// canvas, which happy-dom does not have. It records nothing; MetricChart's
// own test asserts how the chart is driven.
export default class FakeUPlot {
  over = document.createElement('div')
  width = 400
  cursor: { left?: number; idx?: number | null } = {}
  constructor(
    public opts: unknown,
    public data: unknown,
    target?: HTMLElement,
  ) {
    target?.append(document.createElement('canvas'))
  }
  setData(): void {}
  setSize(): void {}
  redraw(): void {}
  destroy(): void {}
  setCursor(): void {}
  valToPos(): number {
    return 0
  }
}
