import ReactDOM from "react-dom/client";
import { BrowserRouter, HashRouter } from "react-router-dom";

import { startBrowserSession } from "./utils/browser-session";
import App from "./App.tsx";
import { ErrorBoundary, reloadOnce } from "./components/error-boundary";
import { IS_DEMO, installDemo } from "./demo";
import { DemoBanner } from "./demo/banner";
import { Provider } from "./provider.tsx";

import "@/styles/globals.css";

// A page chunk from the previous build is gone after an upgrade: reload
// to pick up the new build. When that already happened in the last
// minute, the error reaches the page's ErrorBoundary, which offers a reload.
window.addEventListener("vite:preloadError", (event) => {
  if (reloadOnce()) event.preventDefault();
});

async function start() {
  if (IS_DEMO) installDemo();
  else await startBrowserSession();

  // The demo is static files on GitHub Pages: hash routes need no server.
  const Router = IS_DEMO ? HashRouter : BrowserRouter;

  ReactDOM.createRoot(document.getElementById("root")!).render(
    <Router>
      <Provider>
        <ErrorBoundary fullScreen>
          <App />
        </ErrorBoundary>
        {IS_DEMO && <DemoBanner />}
      </Provider>
    </Router>,
  );
}
void start();
