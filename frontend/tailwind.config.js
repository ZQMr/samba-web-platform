/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{js,ts,jsx,tsx}'],
  theme: {
    extend: {},
  },
  plugins: [require('daisyui')],
  // daisyUI 主题(2026-12-16 视觉返工): 克制的现代私有云后台风。
  // business = 默认深色: slate 深灰蓝底 + indigo 克制强调(DSM/Linear 风);
  // light = 浅色: white/slate-100 底 + slate-800 文字 + indigo 强调;
  // dark = 更深一档(slate-950); synthwave 彩蛋已移除(验收反馈刺眼)。
  // 颜色用 hex(daisyUI 内置主题同款格式; 注意: 裸 oklch 字符串会被
  // daisyUI 判 Invalid color 整主题丢弃, 必须带 oklch() 包裹或直接用 hex)。
  // themes 列表决定哪些主题会生成 CSS 变量 — ThemeMenu 提供的选项必须
  // 都在这里注册。data-theme 由 lib/theme.ts 在 React 挂载前写入 <html>。
  daisyui: {
    themes: [
      {
        business: {
          'color-scheme': 'dark',
          'primary': '#6366f1',
          'primary-content': '#ffffff',
          'secondary': '#38bdf8',
          'secondary-content': '#0f172a',
          'accent': '#34d399',
          'accent-content': '#0f172a',
          'neutral': '#1e293b',
          'neutral-content': '#e2e8f0',
          'base-100': '#0f172a',
          'base-200': '#1e293b',
          'base-300': '#334155',
          'base-content': '#e2e8f0',
          'info': '#38bdf8',
          'success': '#34d399',
          'warning': '#fbbf24',
          'error': '#fb7185',
        },
      },
      {
        light: {
          'color-scheme': 'light',
          'primary': '#4f46e5',
          'primary-content': '#ffffff',
          'secondary': '#0ea5e9',
          'secondary-content': '#ffffff',
          'accent': '#10b981',
          'accent-content': '#ffffff',
          'neutral': '#334155',
          'neutral-content': '#f1f5f9',
          'base-100': '#ffffff',
          'base-200': '#f1f5f9',
          'base-300': '#e2e8f0',
          'base-content': '#1e293b',
          'info': '#0ea5e9',
          'success': '#10b981',
          'warning': '#f59e0b',
          'error': '#f43f5e',
        },
      },
      {
        dark: {
          'color-scheme': 'dark',
          'primary': '#818cf8',
          'primary-content': '#0f172a',
          'secondary': '#38bdf8',
          'secondary-content': '#0f172a',
          'accent': '#34d399',
          'accent-content': '#0f172a',
          'neutral': '#1e293b',
          'neutral-content': '#e2e8f0',
          'base-100': '#020617',
          'base-200': '#0f172a',
          'base-300': '#1e293b',
          'base-content': '#cbd5e1',
          'info': '#38bdf8',
          'success': '#34d399',
          'warning': '#fbbf24',
          'error': '#fb7185',
        },
      },    ],
  },
}
