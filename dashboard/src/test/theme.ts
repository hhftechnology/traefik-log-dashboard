// Switches the app theme the same way the theme provider does: Tailwind's
// dark variant follows the "dark" class on the root element.
export function setTheme(theme: 'light' | 'dark') {
  document.documentElement.classList.toggle('dark', theme === 'dark');
}
