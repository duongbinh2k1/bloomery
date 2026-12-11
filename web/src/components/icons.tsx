import type { ReactNode, SVGProps } from "react";

type IconProps = SVGProps<SVGSVGElement> & { size?: number };

/** Base draws a 24×24 stroke icon; icons are decorative unless labelled. */
function Base({ size = 16, children, ...rest }: IconProps & { children: ReactNode }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" {...rest}>
      {children}
    </svg>
  );
}

export const RunsIcon = (p: IconProps) => <Base {...p}><path d="M5 12h4l3-7 3 14 3-7h1" /></Base>;
export const InboxIcon = (p: IconProps) => <Base {...p}><path d="M3 13h5l2 3h4l2-3h5M5 5h14l2 8v6H3v-6Z" /></Base>;
export const MetricsIcon = (p: IconProps) => <Base {...p}><path d="M4 20V10M10 20V4M16 20v-7M22 20H2" /></Base>;
export const RunnersIcon = (p: IconProps) => (
  <Base {...p}>
    <rect x="3" y="4" width="18" height="7" rx="2" />
    <rect x="3" y="13" width="18" height="7" rx="2" />
    <path d="M7 7.5h.01M7 16.5h.01" />
  </Base>
);
export const ResourcesIcon = (p: IconProps) => <Base {...p}><path d="M4 6h16M4 12h16M4 18h10" /></Base>;
export const SearchIcon = (p: IconProps) => (
  <Base {...p}>
    <circle cx="11" cy="11" r="7" />
    <path d="m20 20-3.5-3.5" />
  </Base>
);
export const PlayIcon = ({ size = 14, ...p }: IconProps) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" {...p}>
    <path d="M7 4v16l13-8Z" />
  </svg>
);
export const PlusIcon = (p: IconProps) => <Base {...p}><path d="M12 5v14M5 12h14" /></Base>;
export const MinusIcon = (p: IconProps) => <Base {...p}><path d="M5 12h14" /></Base>;
export const FitIcon = (p: IconProps) => <Base {...p}><path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" /></Base>;
export const CloseIcon = (p: IconProps) => <Base {...p}><path d="M6 6l12 12M18 6 6 18" /></Base>;
export const ShieldIcon = (p: IconProps) => (
  <Base {...p}>
    <path d="M12 3 4 6v6c0 5 3.5 8 8 9 4.5-1 8-4 8-9V6Z" />
    <path d="m9 12 2 2 4-4" />
  </Base>
);
export const ArrowIcon = (p: IconProps) => <Base {...p}><path d="M5 12h14M13 6l6 6-6 6" /></Base>;

/** BrandMark is the Bloomery flame over the hearth, in its forge tile (docs/assets/logo-mark.svg). */
export function BrandMark() {
  return (
    <svg className="brand-mark" viewBox="0 0 64 64" aria-hidden="true">
      <rect x="2.75" y="2.75" width="58.5" height="58.5" rx="15.25" fill="var(--ember-tint)" stroke="#ff7a1a" strokeOpacity=".55" strokeWidth="1.5" />
      <path d="M33 11c2 9 13 13 13 27a14 14 0 0 1-28 0c0-7 4-11 7-16 .8 3.5 2 5.5 4.5 7C29 22 30 16 33 11Z" fill="#ff7a1a" />
      <path d="M32.5 30c1.5 4.5 6.5 6 6.5 11.5a6.8 6.8 0 0 1-13.6 0c0-4.5 3.5-7 7.1-11.5Z" fill="#ffd2a8" />
      <path d="M17 54h30" stroke="#ff7a1a" strokeOpacity=".6" strokeWidth="2" strokeLinecap="round" />
    </svg>
  );
}
export const SunIcon = (p: IconProps) => (
  <Base {...p}>
    <circle cx="12" cy="12" r="4" />
    <path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
  </Base>
);
export const MoonIcon = (p: IconProps) => <Base {...p}><path d="M20 14.5A8 8 0 0 1 9.5 4 8 8 0 1 0 20 14.5Z" /></Base>;
export const MonitorIcon = (p: IconProps) => (
  <Base {...p}>
    <rect x="3" y="4" width="18" height="12" rx="2" />
    <path d="M8 20h8M12 16v4" />
  </Base>
);
export const KeyIcon = (p: IconProps) => (
  <Base {...p}>
    <circle cx="8" cy="15" r="4" />
    <path d="m10.8 12.2 8.7-8.7M16 7l3 3M14 9l2 2" />
  </Base>
);
