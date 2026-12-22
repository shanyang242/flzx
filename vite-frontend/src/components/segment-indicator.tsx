/** Slide between equal-width items without measuring them on resize. */
export function SegmentIndicator({
  index,
  count,
  inset,
  className,
}: {
  index: number;
  count: number;
  inset: string;
  className: string;
}) {
  if (index < 0 || index >= count) return null;

  return (
    <span aria-hidden className={`pointer-events-none absolute -z-10 ${inset}`}>
      <span
        className={`block h-full motion-safe:transition-transform motion-safe:duration-250 motion-safe:ease-(--ease-slide) ${className}`}
        style={{
          width: `${100 / count}%`,
          transform: `translateX(${index * 100}%)`,
        }}
      />
    </span>
  );
}
