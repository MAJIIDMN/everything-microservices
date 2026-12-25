/**
 * A ref for a button that goes away after its click, such as "Remove". The browser would drop the focus,
 * and the next Tab would start at the top of the page. This gives it to the nearest place around the
 * button that takes it (tabIndex -1) and is still there. The last one is <main>. For a <Link> it goes on
 * the element around it, because a <Link> does not call what a ref returns.
 */
export function passFocusOn(button: HTMLElement | null) {
  return () => {
    if (!button?.contains(document.activeElement)) return
    const heirs: Element[] = []
    for (let place = button.parentElement; place; place = place.parentElement) {
      if (place.tabIndex === -1 && place.hasAttribute('tabindex')) heirs.push(place)
    }
    // React runs this before it takes the button out of the page.
    queueMicrotask(() => {
      const heir = heirs.find((place) => place.isConnected)
      if (heir instanceof HTMLElement) heir.focus({ preventScroll: true })
    })
  }
}
