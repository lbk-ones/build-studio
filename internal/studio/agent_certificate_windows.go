package studio

import (
	"crypto/rand"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows 忽略 Unix 目录权限位。创建时即限制目录及其子文件只允许当前用户和 SYSTEM 访问。
func newCertificateDirectory(parent string) (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;FA;;;SY)")
	if err != nil {
		return "", err
	}
	dir := filepath.Join(parent, "agent-tls-"+rand.Text())
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", err
	}
	attr := windows.SecurityAttributes{SecurityDescriptor: sd}
	attr.Length = uint32(unsafe.Sizeof(attr))
	if err := windows.CreateDirectory(path, &attr); err != nil {
		return "", err
	}
	return dir, nil
}
