import { Checkbox as BaseCheckbox } from "@base-ui/react/checkbox";
import { type ReactNode, useId } from "react";

export interface CheckboxProps {
  readonly checked: boolean;
  readonly onChange: (checked: boolean) => void;
  readonly children: ReactNode;
  /** Help under the label, tied to the box as its description: what ticking it means. */
  readonly description?: ReactNode;
}

export function Checkbox({ checked, onChange, children, description }: CheckboxProps) {
  const id = useId();
  const helpId = `${id}-help`;
  return (
    <div className="flex items-start gap-2 py-1 text-sm">
      <BaseCheckbox.Root
        id={id}
        checked={checked}
        aria-describedby={description ? helpId : undefined}
        onCheckedChange={(next) => onChange(next)}
        className="mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-sm border border-control-line bg-surface data-[checked]:border-accent data-[checked]:bg-accent"
      >
        <BaseCheckbox.Indicator className="text-xs leading-none text-accent-fg">
          ✓
        </BaseCheckbox.Indicator>
      </BaseCheckbox.Root>
      <div className="flex flex-col">
        <label htmlFor={id} className="cursor-pointer">
          {children}
        </label>
        {description ? (
          <span id={helpId} className="max-w-prose text-xs text-muted">
            {description}
          </span>
        ) : null}
      </div>
    </div>
  );
}
