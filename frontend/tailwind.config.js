/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{js,ts,jsx,tsx}'],
  theme: {
    extend: {},
  },
  plugins: [require('daisyui')],
  // daisyUI 主题(2026-12-16 换肤): 默认 business(深灰蓝+靛蓝, NAS 后台风),
  // 备选 light(浅色)/dark(同系更深)/synthwave(彩蛋, 不默认)。data-theme 由
  // lib/theme.ts 在 React 挂载前写入 <html>, 防白屏闪烁。
  // 注意: themes 列表决定哪些主题会生成 CSS 变量 — ThemeMenu 提供的选项
  // 必须都在这里注册, 否则切过去没有样式(踩过 light 没注册的坑)。
  daisyui: {
    themes: ['business', 'light', 'dark', 'synthwave'],
  },
}
