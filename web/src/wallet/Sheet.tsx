import { useEffect, useId, useRef, type ReactNode } from 'react'

/** The wallet's modal bottom sheet (a centred dialog on wide screens). Escape calls onCancel unless busy. */
export function Sheet(props: { title: string; busy?: boolean; onCancel: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  const ids = useId()

  useEffect(() => {
    const dialog = ref.current
    if (dialog && !dialog.open) dialog.showModal?.()
  }, [])

  return (
    <dialog
      ref={ref}
      className="sheet"
      aria-labelledby={`${ids}-h`}
      onCancel={(e) => {
        e.preventDefault()
        if (!props.busy) props.onCancel()
      }}
    >
      <div className="sheet-body">
        <span className="sheet-grip" aria-hidden="true" />
        <h2 id={`${ids}-h`}>{props.title}</h2>
        {props.children}
      </div>
    </dialog>
  )
}
