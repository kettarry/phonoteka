//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <Security/Security.h>
#include <stdlib.h>

static NSMutableDictionary *query(const char *account) {
    return [NSMutableDictionary dictionaryWithDictionary:@{
        (__bridge id)kSecClass: (__bridge id)kSecClassGenericPassword,
        (__bridge id)kSecAttrService: @"org.kettary.media-search.tracker-session",
        (__bridge id)kSecAttrAccount: [NSString stringWithUTF8String:account],
    }];
}
int sessionRead(const char *account, void **out, int *length) {
    @autoreleasepool {
        NSMutableDictionary *q = query(account);
        q[(__bridge id)kSecReturnData] = @YES;
        CFTypeRef result = NULL;
        OSStatus status = SecItemCopyMatching((__bridge CFDictionaryRef)q, &result);
        if (status == errSecItemNotFound) return 0;
        if (status != errSecSuccess) return -1;
        CFDataRef data = (CFDataRef)result;
        CFIndex n = CFDataGetLength(data);
        if (n <= 0 || n > 256 * 1024) { CFRelease(result); return -1; }
        *out = malloc((size_t)n);
        if (!*out) { CFRelease(result); return -1; }
        memcpy(*out, CFDataGetBytePtr(data), (size_t)n);
        *length = (int)n;
        CFRelease(result);
        return 0;
    }
}
int sessionWrite(const char *account, const void *value, int length) {
    @autoreleasepool {
        NSMutableDictionary *q = query(account);
        if (!length) {
            OSStatus status = SecItemDelete((__bridge CFDictionaryRef)q);
            return status == errSecSuccess || status == errSecItemNotFound ? 0 : -1;
        }
        NSDictionary *attrs = @{
            (__bridge id)kSecValueData: [NSData dataWithBytes:value length:(NSUInteger)length],
            (__bridge id)kSecAttrAccessible: (__bridge id)kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
        };
        OSStatus status = SecItemUpdate((__bridge CFDictionaryRef)q, (__bridge CFDictionaryRef)attrs);
        if (status == errSecItemNotFound) {
            [q addEntriesFromDictionary:attrs];
            status = SecItemAdd((__bridge CFDictionaryRef)q, NULL);
        }
        return status == errSecSuccess ? 0 : -1;
    }
}
