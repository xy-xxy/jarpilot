package agent

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"jarpilot/internal/proto"
	"jarpilot/internal/spec"
)

// containerRemoveItems lists what Docker holds for a service. Directories of
// the machine that are mounted from elsewhere are never removed.
func (c *Connector) containerRemoveItems(sp *ServiceSpec) []proto.RemoveItem {
	items := []proto.RemoveItem{}
	rt, err := findContainerRuntime(sp.Container.Runtime)
	var info *containerInspect
	if err == nil {
		info, err = rt.inspect(sp.Name)
	}
	switch {
	case err == nil && ownsContainer(c.paths, sp.Name, info):
		items = append(items, proto.RemoveItem{ID: "container", Label: "容器（含没有挂载到外面的数据）", Path: sp.Name + "（" + shortImageID(info.ID) + "）"})
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return append(items, proto.RemoveItem{ID: "container", Label: "容器、数据卷和镜像", Path: sp.Name, Blocked: err.Error()})
	}
	for i, value := range sp.Container.Mounts {
		mount, err := spec.ParseMount(value)
		if err != nil || strings.HasPrefix(mount.Source, "./") {
			continue
		}
		if mount.Volume {
			if _, err := rt.run(containerQueryTimeout, "volume", "inspect", mount.Source); err == nil {
				items = append(items, proto.RemoveItem{ID: "volume-" + strconv.Itoa(i), Label: "数据卷（删除后无法恢复；其它容器在用时不会删除）", Path: mount.Source, Data: true})
			}
		} else if exists(mount.Source) {
			items = append(items, proto.RemoveItem{ID: "mount-" + strconv.Itoa(i), Label: "挂载的目录或文件", Path: mount.Source, Blocked: "部署时指定的路径，可能与其它程序共用，请在机器上手工处理"})
		}
	}
	for i, image := range containerImages(sp) {
		if _, err := rt.inspectImage(image.ImageID); err == nil {
			items = append(items, proto.RemoveItem{ID: "image-" + strconv.Itoa(i), Label: "镜像（其它容器在用时不会删除）", Path: image.Image + "（" + shortImageID(image.ImageID) + "）"})
		}
	}
	return items
}

// containerImages lists the current image and the earlier ones.
func containerImages(sp *ServiceSpec) []spec.ContainerImage {
	images := []spec.ContainerImage{}
	if sp.Container.ImageID != "" {
		images = append(images, spec.ContainerImage{Image: sp.Container.Image, ImageID: sp.Container.ImageID})
	}
	return append(images, sp.Container.History...)
}

func containerRemoveItem(id string) bool {
	return id == "container" || strings.HasPrefix(id, "volume-") || strings.HasPrefix(id, "image-") || strings.HasPrefix(id, "mount-")
}

func (c *Connector) removeContainerItem(sp *ServiceSpec, id string) error {
	rt, err := findContainerRuntime(sp.Container.Runtime)
	if err != nil {
		return err
	}
	if id == "container" {
		for _, name := range []string{sp.Name, sp.Name + containerOldSuffix} {
			info, err := rt.inspect(name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if !ownsContainer(c.paths, sp.Name, info) {
				continue
			}
			if _, err := rt.run(containerStartTimeout, "rm", "-f", "-v", info.ID); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	kind, number, _ := strings.Cut(id, "-")
	index, err := strconv.Atoi(number)
	if err != nil || index < 0 {
		return fmt.Errorf("没有可删除的项目 %q", id)
	}
	switch kind {
	case "volume":
		if index < len(sp.Container.Mounts) {
			if mount, err := spec.ParseMount(sp.Container.Mounts[index]); err == nil && mount.Volume {
				_, err := rt.run(containerStartTimeout, "volume", "rm", mount.Source)
				return err
			}
		}
	case "image":
		if images := containerImages(sp); index < len(images) {
			// By name if it is still this image: an ID with several names cannot
			// be removed without force.
			ref := images[index].ImageID
			if image, err := rt.inspectImage(images[index].Image); err == nil && image.ID == ref {
				ref = images[index].Image
			}
			_, err := rt.run(containerStartTimeout, "image", "rm", ref)
			return err
		}
	}
	return fmt.Errorf("没有可删除的项目 %q", id)
}
