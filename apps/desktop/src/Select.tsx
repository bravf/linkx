import { useId, useLayoutEffect, useRef, useState } from "react";
import { Check, ChevronDown, Laptop } from "lucide-react";
import { createPortal } from "react-dom";

type Option = { value: string; label: string; detail?: string };

export function Select({
  label,
  value,
  options,
  onChange,
  placeholder,
  disabled,
}: {
  label: string;
  value: string;
  options: Option[];
  onChange: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
}) {
  const id = useId();
  const button = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const [cursor, setCursor] = useState<number | null>(null);
  const selected = options.findIndex((o) => o.value === value);
  const open = cursor !== null && !disabled && options.length > 0;
  const active = Math.min(cursor ?? 0, options.length - 1);
  const close = () => setCursor(null);
  const choose = (i: number) => {
    close();
    onChange(options[i].value);
    button.current?.focus({ preventScroll: true });
  };

  // A modal is in the browser's top layer. Mount its list there too, outside
  // scrolling fields, and choose the side that has space in the viewport.
  useLayoutEffect(() => {
    const list = menu.current,
      trigger = button.current;
    if (!open || !list || !trigger) return;
    const rect = trigger.getBoundingClientRect();
    const width = Math.min(
      innerWidth - 24,
      Math.max(rect.width, options.some((o) => o.detail) ? 258 : 140),
    );
    const below = innerHeight - rect.bottom - 18,
      above = rect.top - 18;
    const up = below < Math.min(list.scrollHeight + 2, 232) && above > below;
    Object.assign(list.style, {
      width: width + "px",
      maxHeight: Math.min(232, up ? above : below) + "px",
      left:
        Math.max(12, Math.min(rect.right - width, innerWidth - width - 12)) +
        "px",
      top: up ? "auto" : rect.bottom + 6 + "px",
      bottom: up ? innerHeight - rect.top + 6 + "px" : "auto",
    });
    const outside = (event: Event) => {
      if (
        !list.contains(event.target as Node) &&
        !trigger.contains(event.target as Node)
      )
        close();
    };
    document.addEventListener("pointerdown", outside, true);
    document.addEventListener("scroll", outside, true);
    window.addEventListener("resize", close);
    return () => {
      document.removeEventListener("pointerdown", outside, true);
      document.removeEventListener("scroll", outside, true);
      window.removeEventListener("resize", close);
    };
  }, [open, options.length]);
  useLayoutEffect(() => {
    if (!open || !menu.current) return;
    const box = menu.current,
      row = box.children[active] as HTMLElement;
    if (row.offsetTop < box.scrollTop) box.scrollTop = row.offsetTop;
    else if (
      row.offsetTop + row.offsetHeight >
      box.scrollTop + box.clientHeight
    )
      box.scrollTop = row.offsetTop + row.offsetHeight - box.clientHeight;
  }, [open, active]);

  return (
    <>
      <button
        type="button"
        className="selectTrigger"
        ref={button}
        role="combobox"
        aria-label={label}
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        aria-haspopup="listbox"
        aria-activedescendant={open ? id + "-" + active : undefined}
        disabled={disabled || !options.length}
        onBlur={close}
        onClick={(e) => {
          e.currentTarget.focus({ preventScroll: true });
          open ? close() : setCursor(Math.max(0, selected));
        }}
        onKeyDown={(e) => {
          if (e.key === "Tab") {
            close();
            return;
          }
          if (e.key === "Escape" && open) {
            e.preventDefault();
            e.stopPropagation();
            close();
            return;
          }
          if (
            !["ArrowDown", "ArrowUp", "Home", "End", "Enter", " "].includes(
              e.key,
            )
          )
            return;
          e.preventDefault();
          if (e.key === "Home") setCursor(0);
          else if (e.key === "End") setCursor(options.length - 1);
          else if (!open) setCursor(Math.max(0, selected));
          else if (e.key === "Enter" || e.key === " ") choose(active);
          else
            setCursor(
              Math.min(
                options.length - 1,
                Math.max(0, active + (e.key === "ArrowDown" ? 1 : -1)),
              ),
            );
        }}
      >
        <span className={selected < 0 ? "placeholder" : ""}>
          {options[selected]?.label ?? placeholder}
        </span>
        <ChevronDown aria-hidden />
      </button>
      {open &&
        createPortal(
          <div
            className="selectMenu"
            id={id}
            ref={menu}
            role="listbox"
            aria-label={label}
            onMouseDown={(e) => e.preventDefault()}
          >
            {options.map((o, i) => (
              <div
                key={o.value}
                id={id + "-" + i}
                role="option"
                aria-selected={selected === i}
                className={active === i ? "highlight" : ""}
                onMouseMove={() => setCursor(i)}
                onClick={() => choose(i)}
              >
                {o.detail && <Laptop aria-hidden />}
                <span className="grow">
                  {o.label}
                  {o.detail && <small>{o.detail}</small>}
                </span>
                {selected === i && <Check aria-hidden />}
              </div>
            ))}
          </div>,
          button.current?.closest("dialog") ?? document.body,
        )}
    </>
  );
}
