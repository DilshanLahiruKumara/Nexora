/** @type {import('tailwindcss').Config} */
const token = (name) => `rgb(var(--${name}) / <alpha-value>)`;

export default {
  darkMode: 'class',
  content: ['./index.html', './src/**/*.{ts,tsx}'],
  theme: {
    // Tight radii: 4-6px controls, 8px dialogs.
    borderRadius: {
      none: '0',
      sm: '3px',
      DEFAULT: '4px',
      md: '4px',
      lg: '6px',
      xl: '8px',
      full: '9999px',
    },
    extend: {
      colors: {
        canvas: token('canvas'),
        sidebar: token('sidebar'),
        surface: token('surface'),
        hover: token('hover'),
        raised: token('raised'),
        line: token('line'),
        fg: token('fg'),
        fg2: token('fg2'),
        fg3: token('fg3'),
        accent: token('accent'),
        ok: token('ok'),
        warn: token('warn'),
        bad: token('bad'),
        // Status dot colours are identical in both themes.
        dot: { active: '#3B82F6', done: '#22C55E', wait: '#F59E0B', fail: '#EF4444' },
      },
      fontFamily: {
        sans: ['"Segoe UI Variable"', '"Segoe UI"', 'system-ui', 'sans-serif'],
        mono: ['"Cascadia Mono"', 'Consolas', 'monospace'],
      },
      boxShadow: {
        dialog: '0 12px 32px rgb(0 0 0 / 0.28)',
      },
    },
  },
  plugins: [],
};
