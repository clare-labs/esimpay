// Small line icons, 20px grid, drawn in currentColor. All decorative: text next to them carries the meaning.
function Icon({ d, className }: { d: string; className?: string }) {
  return (
    <svg
      className={`icon ${className ?? ''}`}
      viewBox="0 0 20 20"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
    >
      <path d={d} />
    </svg>
  )
}

export const BackIcon = () => <Icon d="M12 4.5 6.5 10l5.5 5.5" />
export const NextIcon = () => <Icon d="M8 4.5 13.5 10 8 15.5" />
export const IdIcon = () => <Icon d="M3 5h14v10H3zM6 12.5c.4-1.3 1.3-2 2.5-2s2.1.7 2.5 2M8.5 9.3a1.3 1.3 0 1 0 0-2.6 1.3 1.3 0 0 0 0 2.6M13 8h2M13 11h2" />
export const CheckIcon = () => <Icon d="M4.5 10.5 8 14l7.5-8" />
export const CopyIcon = () => <Icon d="M7 7h9v9H7zM4 13V4h9" />
export const ExternalIcon = () => <Icon d="M11 4h5v5M16 4l-7 7M14 12v4H4V6h4" />
export const SearchIcon = () => <Icon d="M9 15a6 6 0 1 0 0-12 6 6 0 0 0 0 12M13.5 13.5 17 17" />
export const AlertIcon = () => <Icon d="M10 3 2.5 16.5h15zM10 8v4M10 14.2v.1" />
export const ClockIcon = () => <Icon d="M10 17a7 7 0 1 0 0-14 7 7 0 0 0 0 14M10 6v4l2.5 1.5" />
export const MeterIcon = () => <Icon d="M3.5 14.5a6.5 6.5 0 1 1 13 0M10 14.5l3.2-4.7M3.5 17h13" />
