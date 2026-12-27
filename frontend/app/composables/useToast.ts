// One short message at the bottom of the window, for an action whose result has
// no place on the page to be written down. The state is shared so any page can
// raise one without owning a toast element of its own.
let timer: ReturnType<typeof setTimeout> | undefined

export function useToast() {
  const message = useState<string>('toast:message', () => '')
  const visible = useState<boolean>('toast:visible', () => false)

  function showToast(text: string) {
    message.value = text
    visible.value = true
    clearTimeout(timer)
    timer = setTimeout(() => {
      visible.value = false
    }, 2800)
  }

  function hideToast() {
    clearTimeout(timer)
    visible.value = false
  }

  return { message, visible, showToast, hideToast }
}
