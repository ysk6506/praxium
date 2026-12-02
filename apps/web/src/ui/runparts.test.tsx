// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { click, render } from "../test-support/render";
import { Checkbox, Notice, SelectField } from "./index";

afterEach(() => {
  document.body.innerHTML = "";
});

describe("[REQ-736] a checkbox can explain itself", () => {
  it("ties the explanation to the box as its description and calls back with the new state", async () => {
    const onChange = vi.fn();
    const view = await render(
      <Checkbox checked={false} onChange={onChange} description="처음 적용할 때 켜십시오.">
        처음 적용
      </Checkbox>,
    );
    const box = view.container.querySelector('[role="checkbox"]') as HTMLElement;
    const help = view.container.querySelector(
      `#${CSS.escape(box.getAttribute("aria-describedby") ?? "none")}`,
    );
    expect(help?.textContent).toBe("처음 적용할 때 켜십시오.");
    expect(view.container.querySelector("label")?.textContent).toBe("처음 적용");
    await click(box);
    expect(onChange).toHaveBeenCalledWith(true);
    await view.unmount();
  });

  it("has no description to point at when it is given none", async () => {
    const view = await render(
      <Checkbox checked onChange={() => {}}>
        표시
      </Checkbox>,
    );
    const box = view.container.querySelector('[role="checkbox"]') as HTMLElement;
    expect(box.getAttribute("aria-describedby")).toBeNull();
    await view.unmount();
  });
});

describe("[REQ-736] a select field keeps its label on the page", () => {
  const options = [
    { value: "", label: "고르십시오" },
    { value: "src_a", label: "소스 A" },
    { value: "src_b", label: "소스 B" },
  ];

  it("names the select by the label, shows the value, and calls back with the chosen one", async () => {
    const onChange = vi.fn();
    const view = await render(
      <SelectField
        label="소스"
        description="어느 소스를 읽을지 고릅니다."
        value="src_a"
        options={options}
        onChange={onChange}
        required
      />,
    );
    const label = view.container.querySelector("label");
    const select = view.container.querySelector("select") as HTMLSelectElement;
    expect(label?.textContent).toContain("소스");
    expect(label?.textContent).toContain("(필수)");
    expect(label?.getAttribute("for")).toBe(select.id);
    expect(select.value).toBe("src_a");
    expect(select.required).toBe(true);
    expect(select.getAttribute("aria-describedby")).toBeTruthy();
    expect([...select.options].map((o) => o.textContent)).toEqual([
      "고르십시오",
      "소스 A",
      "소스 B",
    ]);
    await act(async () => {
      select.value = "src_b";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(onChange).toHaveBeenCalledWith("src_b");
    await view.unmount();
  });

  it("shows what is wrong as an alert and can be switched off", async () => {
    const view = await render(
      <SelectField
        label="소스"
        value=""
        options={options}
        onChange={() => {}}
        error="소스를 고르십시오."
        disabled
      />,
    );
    const select = view.container.querySelector("select") as HTMLSelectElement;
    expect(select.disabled).toBe(true);
    expect(view.container.querySelector('[role="alert"]')?.textContent).toContain(
      "소스를 고르십시오.",
    );
    await view.unmount();
  });

  it("keeps an option that cannot be picked in the list, disabled, and the others pickable", async () => {
    const view = await render(
      <SelectField
        label="소스"
        value=""
        options={[
          { value: "", label: "고르십시오" },
          { value: "src_a", label: "소스 A" },
          { value: "src_file", label: "소스 F · 파일 소스", disabled: true },
        ]}
        onChange={() => {}}
      />,
    );
    const select = view.container.querySelector("select") as HTMLSelectElement;
    expect([...select.options].map((o) => o.disabled)).toEqual([false, false, true]);
    expect(select.options[2]?.textContent).toContain("파일 소스");
    await view.unmount();
  });
});

describe("[REQ-736] a notice says its tone in a word", () => {
  it("says 안내 by default and 주의 for a warning, and is not a live region", async () => {
    const view = await render(
      <>
        <Notice>처음 실행에는 처음 적용이 필요합니다.</Notice>
        <Notice tone="warn">서버가 수집을 하지 않습니다.</Notice>
      </>,
    );
    const notes = [...view.container.querySelectorAll("p")];
    expect(notes.map((n) => n.textContent)).toEqual([
      "안내처음 실행에는 처음 적용이 필요합니다.",
      "주의서버가 수집을 하지 않습니다.",
    ]);
    expect(view.container.querySelector('[role="alert"], [role="status"], output')).toBeNull();
    await view.unmount();
  });
});
