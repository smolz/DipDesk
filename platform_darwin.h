// What platform_darwin.go calls in platform_darwin.m.

// Serial port. Failures return -1 with errno set.
char *ddPorts(void);                                   // "path<TAB>vendor<TAB>product" lines; the caller frees it
int ddHeldBy(const char *path, char *name, int size);  // 1 when another program has the port open
int ddOpen(const char *path, int *opened);
int ddRead(int fd, void *b, int n);                    // 0 = nothing came within 50 ms, -2 = the port closed
int ddWrite(int fd, const void *b, int n);
int ddClose(int fd);

// Window and shell
void ddRun(const char *url);                           // does not return: quitting ends the program
void ddAlert(const char *text);

// Updates. All but ddBuild and ddUpdateChecked wait for the first thread.
int ddBuild(void);                                     // this app's build number, 0 outside an app
void ddUpdateChecked(void);                            // notes the time, for the daily check
int ddAsk(const char *title, const char *text, const char *yes, const char *no); // 1 = yes; an empty no leaves its button out
void ddTitle(const char *title);
void ddTerminate(void);
