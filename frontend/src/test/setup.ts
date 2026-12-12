import "@testing-library/jest-dom/vitest";
import { beforeEach, vi } from "vitest";
import { i18n, loadLanguageResources } from "../i18n";

// Node 25+ 内置实验性 WebStorage getter 存在但未配置存储文件时返回 undefined，导致 Vitest jsdom 跳过注入。
const jsdomWindow = (globalThis as { jsdom?: { window: Window } }).jsdom?.window;
if (jsdomWindow) {
  if (!window.localStorage) {
    Object.defineProperty(window, "localStorage", { value: jsdomWindow.localStorage, configurable: true });
  }
  if (!window.sessionStorage) {
    Object.defineProperty(window, "sessionStorage", { value: jsdomWindow.sessionStorage, configurable: true });
  }
}

// jsdom 不提供 Canvas 文本测量；测试只验证虚拟窗口和选择语义，不验证真实字体宽度。
beforeEach(async () => {
  await loadLanguageResources("zh-CN");
  await i18n.changeLanguage("zh-CN");
  vi.spyOn(navigator, "languages", "get").mockReturnValue(["zh-CN"]);
  vi.spyOn(navigator, "language", "get").mockReturnValue("zh-CN");
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue({
    measureText: (text: string) => ({ width: text.length * 8 }),
  } as CanvasRenderingContext2D);
});
