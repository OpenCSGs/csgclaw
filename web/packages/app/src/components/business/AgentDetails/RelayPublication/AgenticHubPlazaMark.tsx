import type { SVGProps } from "react";

// AgenticHub brand mark from the AgenticHub demo.
export function AgenticHubPlazaMark({
  size = 32,
  color = "#35a396",
  className,
  ...rest
}: { size?: number; color?: string } & Omit<SVGProps<SVGSVGElement>, "width" | "height">) {
  const ticks = Array.from({ length: 24 }, (_, index) => index * 15);
  return (
    <svg
      viewBox="0 0 96 96"
      width={size}
      height={size}
      className={className}
      role="img"
      aria-hidden="true"
      focusable="false"
      {...rest}
    >
      <g fill="none" stroke={color} strokeLinecap="round">
        <circle cx="48" cy="48" r="13" strokeWidth="9" />
        {ticks.map((angle) => (
          <line key={angle} x1="48" y1="14" x2="48" y2="23" strokeWidth="2.6" transform={`rotate(${angle} 48 48)`} />
        ))}
        <circle cx="48" cy="48" r="39" strokeWidth="2.6" strokeDasharray="26 20" />
      </g>
    </svg>
  );
}
