# Tornado patches to go-webview2

Upstream: https://github.com/jchv/go-webview2 (MIT). Changes made for Tornado:

1. **COM per UI thread**: `NewWithOptions` calls `CoInitializeEx(STA)` on the calling thread.
   Upstream only initialises COM on the main thread, so a WebView created on any other thread
   (Tornado's progress popups) failed and the process exited.
2. **No `log.Fatal`**: environment/controller/settings failures make `NewWithOptions`
   return `nil` instead of killing the process.
3. **Visibility fix**: WebView2 stops painting when its window is created hidden. The controller
   is made visible after embedding and on every `WM_SHOWWINDOW`.
4. **Window options**: `Hidden`, `Style`, `ExStyle`, explicit position (`UsePos`, `X`, `Y`).
5. **Close handler**: `SetCloseHandler(w, func() bool)`; return false to keep the window
   (used for "close to tray").
- WM_CLOSE closes the ICoreWebView2Controller before DestroyWindow (a controller left open on a destroyed popup froze the main window).
