export async function api(path, method = "GET", body, signal) {
  const response = await fetch("/admin/api/" + path, {
    method,
    signal,
    credentials: "same-origin",
    headers: { "Content-Type": "application/json", "X-Slop-Admin": "1" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!response.ok) {
    const error = new Error(
      (await response.text()).trim() || response.statusText,
    );
    error.status = response.status;
    if (response.status === 401 && path !== "session")
      window.dispatchEvent(new Event("session-expired"));
    throw error;
  }
  return response.status === 204 ? null : response.json();
}
export const names = {
  openai: "OpenAI Responses",
  "openai-chat": "OpenAI Chat",
  anthropic: "Anthropic",
  gemini: "Google Gemini",
  qwen: "阿里云千问",
};
export const columns = (items) =>
  items.map(([title, dataIndex, render]) => ({
    title,
    dataIndex,
    key: title,
    render,
  }));
export const number = (v) => Number(v || 0).toLocaleString("zh-CN");
export const money = (v) => "$" + Number(v || 0).toFixed(4);
export const timestamp = (v) =>
  new Date(v * 1000).toLocaleString("zh-CN", { hour12: false });
