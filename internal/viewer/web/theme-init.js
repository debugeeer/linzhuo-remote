(() => {
  try {
    const theme = localStorage.getItem("linzhuo.theme.v1");
    if (theme === "light" || theme === "dark") {
      document.documentElement.dataset.theme = theme;
    } else {
      delete document.documentElement.dataset.theme;
    }
  } catch {
    // Ignore storage access errors in restricted environments.
  }
})();
