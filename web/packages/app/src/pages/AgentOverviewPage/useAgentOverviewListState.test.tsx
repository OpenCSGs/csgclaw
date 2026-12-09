import { act, fireEvent, render, screen } from "@testing-library/react";
import { createMemoryRouter, RouterProvider } from "react-router-dom";
import { expect, it } from "vitest";
import { useAgentOverviewListState } from "./useAgentOverviewListState";

function SearchFixture() {
  const { query, searchInput } = useAgentOverviewListState(() => {});
  return (
    <>
      <input {...searchInput} />
      <output>{query}</output>
    </>
  );
}

function renderSearch() {
  const router = createMemoryRouter([{ path: "/agents", element: <SearchFixture /> }], {
    initialEntries: ["/agents"],
  });
  render(<RouterProvider router={router} />);
  return { router, input: screen.getByRole<HTMLInputElement>("textbox"), results: screen.getByRole("status") };
}

it("keeps IME text in the input and commits only the final candidate", () => {
  const { router, input, results } = renderSearch();
  const initialKey = router.state.location.key;
  fireEvent.compositionStart(input);
  act(() => {
    fireEvent.input(input, { target: { value: "zhong" }, inputType: "insertCompositionText", isComposing: true });
    expect(input.value).toBe("zhong");
  });
  expect(results).toBeEmptyDOMElement();
  expect(router.state.location.key).toBe(initialKey);

  fireEvent.input(input, { target: { value: "中" }, inputType: "insertCompositionText", isComposing: true });
  fireEvent.compositionEnd(input, { data: "中" });
  const committedKey = router.state.location.key;
  expect(committedKey).not.toBe(initialKey);
  expect(router.state.location.state.agentOverviewList.query).toBe("中");
  expect(results).toHaveTextContent("中");

  fireEvent.input(input, { target: { value: "中" }, inputType: "insertText" });
  expect(router.state.location.key).toBe(committedKey);
  expect(input).toHaveValue("中");
  router.dispose();
});

it("updates ordinary input immediately and restores the search on history navigation", async () => {
  const { router, input, results } = renderSearch();
  act(() => {
    fireEvent.input(input, { target: { value: "agent" }, inputType: "insertText" });
    expect(input.value).toBe("agent");
  });
  expect(results).toHaveTextContent("agent");

  await act(() => router.navigate("/agents?tab=plaza"));
  fireEvent.input(input, { target: { value: "cloud" } });
  fireEvent.input(input, { target: { value: "" } });
  expect(results).toBeEmptyDOMElement();
  await act(() => router.navigate(-1));
  expect(input).toHaveValue("agent");
  expect(results).toHaveTextContent("agent");
  await act(() => router.navigate(1));
  expect(input).toHaveValue("");
  router.dispose();
});
