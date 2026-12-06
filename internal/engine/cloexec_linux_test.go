package engine

import "syscall"

// testCloexec makes a test socket close-on-exec at once.
const testCloexec = syscall.SOCK_CLOEXEC
