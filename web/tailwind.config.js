export default {
  darkMode: ['selector', '[data-theme="dark"]'],
  content: ['./index.html', './src/**/*.{vue,js}'],
  theme: {
    extend: {
      colors: {
        accent: {
          DEFAULT: '#3D6FD5',
          hover: '#305EC0',
          dark: '#4F80E8'
        }
      }
    }
  },
  plugins: []
}
