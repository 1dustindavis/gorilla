using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;
using FlaUI.Core;
using FlaUI.Core.AutomationElements;
using FlaUI.Core.Capturing;
using FlaUI.UIA3;

namespace Gorilla.UI.App.WindowsUiTests;

internal sealed class GorillaAppSession : IDisposable
{
    private const int SwRestore = 9;
    private const uint SwpNoSize = 0x0001;
    private const uint SwpNoMove = 0x0002;
    private const uint SwpShowWindow = 0x0040;
    private static readonly nint HwndTopmost = new(-1);
    private static readonly nint HwndNotTopmost = new(-2);

    private readonly string _artifactsDirectory;
    private readonly Application _application;
    private readonly Process _process;
    private readonly UIA3Automation _automation;

    private GorillaAppSession(Application application, Process process, UIA3Automation automation, string artifactsDirectory)
    {
        _application = application;
        _process = process;
        _automation = automation;
        _artifactsDirectory = artifactsDirectory;
    }

    public Window MainWindow { get; private set; } = null!;

    public double WindowScale
    {
        get
        {
            var dpi = GetDpiForWindow(_process.MainWindowHandle);
            return dpi == 0 ? throw new InvalidOperationException("Could not read the app window DPI.") : dpi / 96.0;
        }
    }

    public void ResizeWindow(int width, int height)
    {
        const uint swpNoZOrder = 0x0004;
        var hwnd = _process.MainWindowHandle;
        _ = ShowWindow(hwnd, SwRestore);
        if (!SetWindowPos(hwnd, 0, 0, 0, width, height, SwpNoMove | swpNoZOrder))
        {
            throw new InvalidOperationException("Could not resize the App Catalog window.");
        }
    }

    public static GorillaAppSession Launch()
    {
        var appUserModelId = Environment.GetEnvironmentVariable("GORILLA_UI_APP_ID");
        var appExePath = Environment.GetEnvironmentVariable("GORILLA_UI_APP_EXE");
        if (string.IsNullOrWhiteSpace(appUserModelId) && string.IsNullOrWhiteSpace(appExePath))
        {
            throw new InvalidOperationException("Set GORILLA_UI_APP_EXE for source-built UI tests or GORILLA_UI_APP_ID for installed-package UI tests.");
        }
        if (string.IsNullOrWhiteSpace(appUserModelId) && !File.Exists(appExePath))
        {
            throw new FileNotFoundException($"GORILLA_UI_APP_EXE path does not exist: {appExePath}", appExePath);
        }

        var artifactsDirectory = Environment.GetEnvironmentVariable("WINDOWS_UI_TEST_ARTIFACTS_DIR");
        if (string.IsNullOrWhiteSpace(artifactsDirectory))
        {
            artifactsDirectory = Path.Combine(Path.GetTempPath(), "gorilla-ui-windows-ui-test-artifacts");
        }
        Directory.CreateDirectory(artifactsDirectory);

        var application = !string.IsNullOrWhiteSpace(appUserModelId)
            ? Application.LaunchStoreApp(appUserModelId)
            : Application.Launch(appExePath!);
        var process = Process.GetProcessById(application.ProcessId);
        var automation = new UIA3Automation();
        var session = new GorillaAppSession(application, process, automation, artifactsDirectory);
        try
        {
            session.MainWindow = session.WaitForMainWindow(TimeSpan.FromSeconds(30));
            return session;
        }
        catch (Exception ex)
        {
            session.CaptureFailure(ex, "app-launch");
            session.Dispose();
            throw;
        }
    }

    public T WaitFor<T>(Func<T?> probe, TimeSpan? timeout = null) where T : class
    {
        var limit = timeout ?? TimeSpan.FromSeconds(30);
        var sw = Stopwatch.StartNew();
        Exception? lastError = null;
        while (sw.Elapsed < limit)
        {
            ThrowIfExited();
            try
            {
                var value = probe();
                if (value is not null)
                {
                    return value;
                }
            }
            catch (Exception ex)
            {
                lastError = ex;
            }
            Thread.Sleep(250);
        }

        throw new TimeoutException($"Timed out after {limit.TotalSeconds:n0}s waiting for UI state.", lastError);
    }

    public void WaitUntil(Func<bool> condition, TimeSpan? timeout = null)
    {
        _ = WaitFor<object>(() => condition() ? new object() : null, timeout);
    }

    public AutomationElement FocusedElement() => _automation.FocusedElement();

    public void FocusForKeyboard(AutomationElement element, TimeSpan? timeout = null)
    {
        RefreshAndFocusMainWindow();
        element.Focus();
        WaitUntil(
            () =>
            {
                try
                {
                    return _automation.Compare(_automation.FocusedElement(), element);
                }
                catch
                {
                    return element.Properties.HasKeyboardFocus.ValueOrDefault;
                }
            },
            timeout ?? TimeSpan.FromSeconds(5)
        );
    }

    public void AssertStillRunning(TimeSpan duration)
    {
        var sw = Stopwatch.StartNew();
        while (sw.Elapsed < duration)
        {
            ThrowIfExited();
            Thread.Sleep(100);
        }
    }

    public void CaptureCheckpoint(string name, bool includeAutomationTree = false)
    {
        CaptureWindowScreenshot(name);

        if (includeAutomationTree)
        {
            var checkpointTree = $"automation-tree-{SafeFileName(name)}.txt";
            CaptureAutomationTree(checkpointTree, "automation-tree.txt");
        }
        CaptureProcessInfo();
    }

    private void CaptureAutomationTree(string fileName, string latestFileName)
    {
        RefreshAndFocusMainWindow();

        var builder = new StringBuilder();
        builder.AppendLine("UI Automation tree");
        try
        {
            AppendAutomationElement(builder, MainWindow, 0);
        }
        catch (Exception ex)
        {
            builder.Append("TreeCaptureError=").Append(ex.GetType().Name).Append(": ").AppendLine(ex.Message);
        }
        // Both files should describe the same instant, even during an active install.
        var tree = builder.ToString();
        BestEffort(() => File.WriteAllText(Path.Combine(_artifactsDirectory, fileName), tree));
        BestEffort(() => File.WriteAllText(Path.Combine(_artifactsDirectory, latestFileName), tree));
    }

    public void CaptureProcessInfo(string fileName = "process-info.txt")
    {
        BestEffort(() => File.WriteAllText(Path.Combine(_artifactsDirectory, fileName), BuildProcessInfo()));
    }

    public void CaptureFailure(Exception exception, string testName)
    {
        BestEffort(() =>
        {
            File.WriteAllText(
                Path.Combine(_artifactsDirectory, $"failure-{SafeFileName(testName)}.txt"),
                exception + Environment.NewLine + BuildProcessInfo());
        });
        CaptureWindowScreenshot($"failure-{SafeFileName(testName)}");
        CaptureAutomationTree($"automation-tree-failure-{SafeFileName(testName)}.txt", "automation-tree-failure.txt");
        CaptureProcessInfo();
    }

    private void CaptureWindowScreenshot(string name)
    {
        RefreshAndFocusMainWindow();
        BestEffort(() =>
        {
            var screenshotsDirectory = Path.Combine(_artifactsDirectory, "screenshots");
            Directory.CreateDirectory(screenshotsDirectory);
            using var image = MainWindow.Capture();
            image.Save(Path.Combine(screenshotsDirectory, SafeFileName(name) + ".png"));
        });
    }

    private void RefreshAndFocusMainWindow()
    {
        BestEffort(() =>
        {
            var current = _application.GetMainWindow(_automation, TimeSpan.FromMilliseconds(500));
            if (current is not null)
            {
                MainWindow = current;
            }

            _process.Refresh();
            var hwnd = _process.MainWindowHandle;
            if (hwnd != nint.Zero)
            {
                _ = ShowWindow(hwnd, SwRestore);
                _ = SetWindowPos(hwnd, HwndTopmost, 0, 0, 0, 0, SwpNoMove | SwpNoSize | SwpShowWindow);
                _ = SetForegroundWindow(hwnd);
                _ = SetWindowPos(hwnd, HwndNotTopmost, 0, 0, 0, 0, SwpNoMove | SwpNoSize | SwpShowWindow);
            }

            MainWindow.Focus();
            Thread.Sleep(250);
        });
    }

    private string BuildProcessInfo()
    {
        var lines = new List<string>
        {
            $"ProcessId: {_process.Id}",
            $"ProcessName: {BestEffortValue(() => _process.ProcessName)}",
            $"StartTimeUtc: {BestEffortValue(() => _process.StartTime.ToUniversalTime().ToString("O"))}",
            $"HasExited: {BestEffortValue(() => _process.HasExited.ToString())}"
        };
        if (BestEffortValue(() => _process.HasExited.ToString()) == bool.TrueString)
        {
            lines.Add($"ExitCode: {BestEffortValue(() => _process.ExitCode.ToString())}");
            lines.Add($"ExitTimeUtc: {BestEffortValue(() => _process.ExitTime.ToUniversalTime().ToString("O"))}");
        }
        return string.Join(Environment.NewLine, lines) + Environment.NewLine;
    }

    private static void AppendAutomationElement(StringBuilder builder, AutomationElement element, int depth)
    {
        var indent = new string(' ', depth * 2);
        builder.Append(indent);
        builder.Append("ControlType=").Append(BestEffortValue(() => element.ControlType.ToString()));
        builder.Append(" AutomationId=").Append(Quote(BestEffortValue(() => element.AutomationId)));
        builder.Append(" Name=").Append(Quote(BestEffortValue(() => element.Name)));
        builder.Append(" Enabled=").Append(BestEffortValue(() => element.IsEnabled.ToString()));
        builder.Append(" Offscreen=").Append(BestEffortValue(() => element.IsOffscreen.ToString()));
        builder.AppendLine();

        AutomationElement[] children;
        try
        {
            children = element.FindAllChildren();
        }
        catch (Exception ex)
        {
            builder.Append(indent).Append("  ChildrenError=").Append(ex.GetType().Name).Append(": ").AppendLine(ex.Message);
            return;
        }
        foreach (var child in children)
        {
            try
            {
                AppendAutomationElement(builder, child, depth + 1);
            }
            catch (Exception ex)
            {
                builder.Append(indent).Append("  ChildError=").Append(ex.GetType().Name).Append(": ").AppendLine(ex.Message);
            }
        }
    }

    private static string Quote(string value) => $"\"{value.Replace("\"", "\\\"")}\"";

    private static string SafeFileName(string value) =>
        string.Concat(value.Select(c => Path.GetInvalidFileNameChars().Contains(c) ? '_' : c));

    private static void BestEffort(Action action)
    {
        try
        {
            action();
        }
        catch
        {
            // Diagnostics must never mask the original test result.
        }
    }

    private static string BestEffortValue(Func<string> value)
    {
        try
        {
            return value() ?? "<null>";
        }
        catch (Exception ex)
        {
            return $"<unavailable: {ex.GetType().Name}>";
        }
    }

    private Window WaitForMainWindow(TimeSpan timeout)
    {
        return WaitFor(() =>
        {
            try
            {
                return _application.GetMainWindow(_automation, TimeSpan.FromMilliseconds(250));
            }
            catch
            {
                ThrowIfExited();
                return null;
            }
        }, timeout);
    }

    private void ThrowIfExited()
    {
        try
        {
            if (!_process.HasExited)
            {
                return;
            }
            throw new InvalidOperationException($"Gorilla.UI.App exited unexpectedly. ExitCode={_process.ExitCode}.");
        }
        catch (InvalidOperationException)
        {
            throw;
        }
        catch
        {
            throw new InvalidOperationException("Gorilla.UI.App process is unavailable.");
        }
    }

    public void Dispose()
    {
        try
        {
            if (!_application.HasExited)
            {
                _application.Close();
            }
        }
        catch
        {
            // Fall through to hard kill.
        }
        try
        {
            if (!_application.HasExited)
            {
                _application.Kill();
            }
        }
        catch
        {
            // Best-effort cleanup.
        }
        _process.Dispose();
        _automation.Dispose();
    }

    [DllImport("user32.dll")]
    private static extern uint GetDpiForWindow(nint hWnd);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool ShowWindow(nint hWnd, int nCmdShow);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetForegroundWindow(nint hWnd);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetWindowPos(
        nint hWnd,
        nint hWndInsertAfter,
        int x,
        int y,
        int cx,
        int cy,
        uint flags
    );
}
