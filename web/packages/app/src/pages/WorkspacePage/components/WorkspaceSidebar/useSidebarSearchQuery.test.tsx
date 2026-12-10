import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useSidebarSearchQuery } from "./useSidebarSearchQuery";

function SearchFixture() {
  const { query, inputProps } = useSidebarSearchQuery();
  return (
    <>
      <input aria-label="search" {...inputProps} />
      <output>{query}</output>
    </>
  );
}

describe("useSidebarSearchQuery", () => {
  it("keeps IME text in the input and commits only the final candidate", () => {
    render(<SearchFixture />);
    const input = screen.getByRole<HTMLInputElement>("textbox");
    const results = screen.getByRole("status");

    fireEvent.compositionStart(input);
    fireEvent.input(input, { target: { value: "zhong" } });
    expect(input).toHaveValue("zhong");
    expect(results).toBeEmptyDOMElement();

    fireEvent.input(input, { target: { value: "中" } });
    expect(results).toBeEmptyDOMElement();

    fireEvent.compositionEnd(input, { data: "中" });
    expect(input).toHaveValue("中");
    expect(results).toHaveTextContent("中");
  });

  it("updates ordinary typing immediately", () => {
    render(<SearchFixture />);
    const input = screen.getByRole<HTMLInputElement>("textbox");
    const results = screen.getByRole("status");

    fireEvent.input(input, { target: { value: "agent" } });
    expect(input).toHaveValue("agent");
    expect(results).toHaveTextContent("agent");
  });
});
