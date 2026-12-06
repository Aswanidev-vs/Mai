//go:build windows

package main

import (
	"fmt"

	vk "github.com/user/mai/native/third_party/vk"
)

func printVulkanInfo() error {
	if err := vk.Load(); err != nil {
		return err
	}
	inst, err := vk.CreateInstance(vk.InstanceConfig{ApplicationName: "Mai Native Info", EngineName: "Mai Native"})
	if err != nil {
		return err
	}
	defer inst.Destroy()
	devices, err := inst.EnumeratePhysicalDevices()
	if err != nil {
		return err
	}
	for i, pd := range devices {
		info := pd.Info()
		fmt.Printf("GPU%d: %s (%s, Vulkan %d.%d.%d)\n", i, info.Name, info.Type,
			vk.VersionMajor(info.APIVersion), vk.VersionMinor(info.APIVersion), vk.VersionPatch(info.APIVersion))
	}
	return nil
}
