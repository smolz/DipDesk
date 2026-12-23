// The macOS parts that need Apple's own frameworks.

#import <Cocoa/Cocoa.h>
#import <IOKit/IOKitLib.h>
#import <IOKit/serial/IOSerialKeys.h>
#import <WebKit/WebKit.h>
#include <errno.h>
#include <fcntl.h>
#include <libproc.h>
#include <sys/ioctl.h>
#include <sys/select.h>
#include <termios.h>
#include <unistd.h>

#include "platform_darwin.h"

extern void ddQuit(void); // in platform_darwin.go
extern void ddUpdate(int manual); // in update_darwin.go

// ---------------------------------------------------------------------------
// Serial port

// usbNumber looks for a value on a port, then on each device above it.
static int usbNumber(io_object_t port, CFStringRef key) {
  int n = -1;
  CFTypeRef v = IORegistryEntrySearchCFProperty(port, kIOServicePlane, key, kCFAllocatorDefault,
                                                kIORegistryIterateRecursively | kIORegistryIterateParents);
  if (v) {
    if (CFGetTypeID(v) == CFNumberGetTypeID()) CFNumberGetValue(v, kCFNumberIntType, &n);
    CFRelease(v);
  }
  return n;
}

char *ddPorts(void) {
  @autoreleasepool {
    NSMutableString *out = [NSMutableString string];
    io_iterator_t it = 0;
    if (IOServiceGetMatchingServices(kIOMainPortDefault, IOServiceMatching(kIOSerialBSDServiceValue), &it) == KERN_SUCCESS) {
      io_object_t p;
      while ((p = IOIteratorNext(it))) {
        NSString *path = CFBridgingRelease(IORegistryEntryCreateCFProperty(p, CFSTR(kIOCalloutDeviceKey), kCFAllocatorDefault, 0));
        int vid = usbNumber(p, CFSTR("idVendor")), pid = usbNumber(p, CFSTR("idProduct"));
        if (path && vid >= 0) [out appendFormat:@"%@\t%04x\t%04x\n", path, vid, pid]; // no USB ID: Bluetooth and the like
        IOObjectRelease(p);
      }
      IOObjectRelease(it);
    }
    return strdup(out.UTF8String);
  }
}

int ddHeldBy(const char *path, char *name, int size) {
  pid_t pids[64];
  int n = proc_listpidspath(PROC_ALL_PIDS, 0, path, 0, pids, sizeof pids) / (int)sizeof(pid_t);
  for (int i = 0; i < n; i++) {
    if (pids[i] == 0 || pids[i] == getpid()) continue;
    if (proc_name(pids[i], name, (uint32_t)size) <= 0) strlcpy(name, "another program", (size_t)size);
    return 1;
  }
  return 0;
}

// ddOpen: 115200 8N1, no flow control, every byte passed through untouched.
int ddOpen(const char *path, int *opened) {
  *opened = 0;
  int fd = open(path, O_RDWR | O_NOCTTY | O_NONBLOCK | O_CLOEXEC);
  if (fd < 0) return -1;
  *opened = 1;
  struct termios t;
  if (tcgetattr(fd, &t) == 0) {
    cfmakeraw(&t);
    t.c_cflag &= ~(tcflag_t)(CRTSCTS | PARENB | CSTOPB | CSIZE);
    t.c_cflag |= CS8 | CREAD | CLOCAL;
    t.c_cc[VMIN] = 1;
    t.c_cc[VTIME] = 0;
    cfsetspeed(&t, B115200);
    if (tcsetattr(fd, TCSANOW, &t) == 0) {
      int lines = TIOCM_DTR | TIOCM_RTS;
      ioctl(fd, TIOCEXCL); // no one else may open it now
      ioctl(fd, TIOCMBIS, &lines);
      tcflush(fd, TCIOFLUSH);
      return fd;
    }
  }
  int e = errno;
  close(fd);
  errno = e;
  return -1;
}

static int ready(int fd, int writing, int ms) {
  fd_set s;
  FD_ZERO(&s);
  FD_SET(fd, &s);
  struct timeval tv = {ms / 1000, (ms % 1000) * 1000};
  int r = select(fd + 1, writing ? NULL : &s, writing ? &s : NULL, NULL, &tv);
  return r < 0 && errno == EINTR ? 0 : r;
}

int ddRead(int fd, void *b, int n) {
  int r = ready(fd, 0, 50);
  if (r <= 0) return r;
  r = (int)read(fd, b, (size_t)n);
  if (r < 0 && (errno == EAGAIN || errno == EINTR)) return 0;
  return r == 0 ? -2 : r; // ready, yet nothing to read: it is gone
}

int ddWrite(int fd, const void *b, int n) {
  int done = 0;
  while (done < n) {
    int r = (int)write(fd, (const char *)b + done, (size_t)(n - done));
    if (r > 0) {
      done += r;
      continue;
    }
    if (r < 0 && errno != EAGAIN && errno != EINTR) return -1;
    r = ready(fd, 1, 2000);
    if (r < 0) return -1;
    if (r == 0) {
      errno = ETIMEDOUT;
      return -1;
    }
  }
  return done;
}

int ddClose(int fd) {
  tcflush(fd, TCIOFLUSH); // otherwise closing waits for a NanoVNA that has stopped listening
  return close(fd);
}

// ---------------------------------------------------------------------------
// Window and shell

static NSString *const lastCheck = @"LastUpdateCheck";

@interface DipDeskApp : NSObject <NSApplicationDelegate, WKNavigationDelegate>
@property(strong) NSURL *url;
@property(strong) NSWindow *window;
@property(strong) WKWebView *web;
@property BOOL quitting;
@end

@implementation DipDeskApp

- (void)applicationDidFinishLaunching:(NSNotification *)n {
  WKWebViewConfiguration *c = [WKWebViewConfiguration new];
  c.websiteDataStore = [WKWebsiteDataStore nonPersistentDataStore]; // DipDesk keeps its own files
  NSRect r = NSMakeRect(0, 0, 1360, 860);
  self.window = [[NSWindow alloc] initWithContentRect:r
                                            styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable
                                              backing:NSBackingStoreBuffered
                                                defer:NO];
  self.window.releasedWhenClosed = NO;
  self.window.title = @"DipDesk";
  self.window.contentMinSize = NSMakeSize(1080, 700);
  self.window.tabbingMode = NSWindowTabbingModeDisallowed;
  self.web = [[WKWebView alloc] initWithFrame:r configuration:c];
  self.web.navigationDelegate = self;
  self.window.contentView = self.web;
  [self.window center];
  [self.window setFrameAutosaveName:@"DipDesk"]; // comes back where it was left
  [self.web loadRequest:[NSURLRequest requestWithURL:self.url]];
  [self.window makeKeyAndOrderFront:nil];
  [self.window makeFirstResponder:self.web];
  [NSApp activateIgnoringOtherApps:YES];
  NSDate *last = [NSUserDefaults.standardUserDefaults objectForKey:lastCheck];
  if (ddBuild() > 0 && (![last isKindOfClass:NSDate.class] || fabs(last.timeIntervalSinceNow) > 24 * 3600)) ddUpdate(0);
}

- (void)checkForUpdates:(id)s {
  ddUpdate(1);
}

- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)a {
  return YES;
}

- (BOOL)applicationSupportsSecureRestorableState:(NSApplication *)a {
  return YES;
}

// Quitting waits until the NanoVNA has its own settings back.
- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)a {
  if (!self.quitting) {
    self.quitting = YES;
    [self.window orderOut:nil];
    [self.web loadHTMLString:@"" baseURL:nil]; // drops the sweep in progress
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
      ddQuit();
      [self performSelectorOnMainThread:@selector(quitNow) withObject:nil waitUntilDone:NO modes:@[ NSDefaultRunLoopMode, NSModalPanelRunLoopMode ]];
    });
  }
  return NSTerminateLater;
}

- (void)quitNow {
  [NSApp replyToApplicationShouldTerminate:YES];
}

// Only DipDesk's own page belongs in this window: a file dropped on it must not replace it.
- (void)webView:(WKWebView *)w decidePolicyForNavigationAction:(WKNavigationAction *)a decisionHandler:(void (^)(WKNavigationActionPolicy))reply {
  NSURL *u = a.request.URL;
  BOOL ours = [u.scheme isEqual:@"about"] || ([u.host isEqual:self.url.host] && [u.port isEqual:self.url.port]);
  reply(ours ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}

- (void)webViewWebContentProcessDidTerminate:(WKWebView *)w {
  if (!self.quitting) [w loadRequest:[NSURLRequest requestWithURL:self.url]];
}

- (void)zoomIn:(id)s {
  self.web.pageZoom = MIN(self.web.pageZoom * 1.1, 3);
}

- (void)zoomOut:(id)s {
  self.web.pageZoom = MAX(self.web.pageZoom / 1.1, 0.5);
}

- (void)zoomReset:(id)s {
  self.web.pageZoom = 1;
}

@end

static NSMenuItem *item(NSMenu *m, NSString *title, SEL what, NSString *key) {
  return [m addItemWithTitle:title action:what keyEquivalent:key];
}

static NSMenu *submenu(NSMenu *bar, NSString *title) {
  NSMenu *m = [[NSMenu alloc] initWithTitle:title];
  [bar addItemWithTitle:title action:nil keyEquivalent:@""].submenu = m;
  return m;
}

static NSMenu *menuBar(void) {
  NSMenu *bar = [NSMenu new], *m = submenu(bar, @"DipDesk");
  item(m, @"About DipDesk", @selector(orderFrontStandardAboutPanel:), @"");
  item(m, @"Check for Updates…", @selector(checkForUpdates:), @"");
  [m addItem:NSMenuItem.separatorItem];
  item(m, @"Hide DipDesk", @selector(hide:), @"h");
  item(m, @"Hide Others", @selector(hideOtherApplications:), @"h").keyEquivalentModifierMask = NSEventModifierFlagCommand | NSEventModifierFlagOption;
  item(m, @"Show All", @selector(unhideAllApplications:), @"");
  [m addItem:NSMenuItem.separatorItem];
  item(m, @"Quit DipDesk", @selector(terminate:), @"q");

  m = submenu(bar, @"Edit"); // without it Cmd-C and Cmd-V do nothing
  item(m, @"Undo", @selector(undo:), @"z");
  item(m, @"Redo", @selector(redo:), @"Z");
  [m addItem:NSMenuItem.separatorItem];
  item(m, @"Cut", @selector(cut:), @"x");
  item(m, @"Copy", @selector(copy:), @"c");
  item(m, @"Paste", @selector(paste:), @"v");
  item(m, @"Select All", @selector(selectAll:), @"a");

  m = submenu(bar, @"View");
  item(m, @"Actual Size", @selector(zoomReset:), @"0");
  item(m, @"Zoom In", @selector(zoomIn:), @"+");
  NSMenuItem *plain = item(m, @"Zoom In", @selector(zoomIn:), @"="); // the same key without Shift
  plain.hidden = YES;
  plain.allowsKeyEquivalentWhenHidden = YES;
  item(m, @"Zoom Out", @selector(zoomOut:), @"-");
  [m addItem:NSMenuItem.separatorItem];
  item(m, @"Enter Full Screen", @selector(toggleFullScreen:), @"f").keyEquivalentModifierMask = NSEventModifierFlagCommand | NSEventModifierFlagControl;

  m = submenu(bar, @"Window");
  item(m, @"Close", @selector(performClose:), @"w");
  item(m, @"Minimize", @selector(performMiniaturize:), @"m");
  item(m, @"Zoom", @selector(performZoom:), @"");
  NSApp.windowsMenu = m;
  return bar;
}

void ddRun(const char *url) {
  @autoreleasepool {
    static DipDeskApp *d; // NSApp does not keep its delegate alive
    [NSApplication sharedApplication];
    NSApp.activationPolicy = NSApplicationActivationPolicyRegular;
    d = [DipDeskApp new];
    d.url = [NSURL URLWithString:@(url)];
    NSApp.delegate = d;
    NSApp.mainMenu = menuBar();
    [NSApp run];
  }
}

void ddAlert(const char *text) {
  @autoreleasepool {
    [NSApplication sharedApplication];
    NSApp.activationPolicy = NSApplicationActivationPolicyRegular;
    [NSApp activateIgnoringOtherApps:YES];
    NSAlert *a = [NSAlert new];
    a.alertStyle = NSAlertStyleCritical;
    a.messageText = @"DipDesk";
    a.informativeText = @(text) ?: @"";
    [a runModal];
  }
}

// ---------------------------------------------------------------------------
// Updates

int ddBuild(void) {
  @autoreleasepool {
    return [[NSBundle.mainBundle objectForInfoDictionaryKey:@"CFBundleVersion"] intValue];
  }
}

void ddUpdateChecked(void) {
  @autoreleasepool {
    [NSUserDefaults.standardUserDefaults setObject:NSDate.date forKey:lastCheck];
  }
}

// onMain runs a block on the first thread and waits for it. dispatch_sync would
// hold up the main queue for as long as a message is on screen.
static void onMain(void (^b)(void)) {
  [[NSBlockOperation blockOperationWithBlock:b] performSelectorOnMainThread:@selector(start) withObject:nil waitUntilDone:YES];
}

int ddAsk(const char *title, const char *text, const char *yes, const char *no) {
  @autoreleasepool {
    __block int r = 0;
    onMain(^{
      NSAlert *a = [NSAlert new];
      a.messageText = @(title) ?: @"";
      a.informativeText = @(text) ?: @"";
      [a addButtonWithTitle:@(yes)];
      if (*no) [a addButtonWithTitle:@(no)];
      r = [a runModal] == NSAlertFirstButtonReturn;
    });
    return r;
  }
}

void ddTitle(const char *title) {
  @autoreleasepool {
    NSString *t = @(title);
    onMain(^{
      ((DipDeskApp *)NSApp.delegate).window.title = t;
    });
  }
}

void ddTerminate(void) {
  [NSApp performSelectorOnMainThread:@selector(terminate:) withObject:nil waitUntilDone:NO];
}
