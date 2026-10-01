// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: GPL-2.0-only
/* Kernel-owned, coherent packet buffers for the emulated mlx5 server.
 * DMA is synchronous with a BAR doorbell, never initiated by peer arrival.
 * The misc endpoint is exclusive; closing it revokes addresses before freeing
 * buffers. No physical addresses or movable userspace pages are exported.
 */
#include <linux/dma-mapping.h>
#include <linux/fs.h>
#include <linux/io.h>
#include <linux/kref.h>
#include <linux/miscdevice.h>
#include <linux/module.h>
#include <linux/mutex.h>
#include <linux/pci.h>
#include <linux/slab.h>
#include <linux/uaccess.h>
#include <linux/uio_driver.h>

#define PACKET_MAX 9238
#define PACKET_BAR 1
#define RX_LENGTH 0x08
#define FEATURES 0x60
#define TX_ADDRESS 0x68
#define RX_ADDRESS 0x70
#define RX_FETCH 0x78
#define RX_RESULT 0x80
#define BATCH_ADDRESS 0x88
#define BATCH_FETCH 0x90
#define BATCH_RESULT 0x98
#define BATCH_TX_ADDRESS 0xb0
#define BATCH_SIZE (8 + 16 * ((8 + PACKET_MAX + 7) & ~7))

struct packet_dma {
 struct pci_dev *pdev;
 struct uio_info uio;
 struct miscdevice misc;
 struct mutex lock;
 struct kref refs;
 void __iomem *bar;
 void *rx, *tx, *batch, *tx_batch;
 dma_addr_t rx_dma, tx_dma, batch_dma, tx_batch_dma;
 bool dead, opened;
};

static void packet_destroy(struct kref *ref)
{
 struct packet_dma *d = container_of(ref, struct packet_dma, refs);
 pci_dev_put(d->pdev);
 kfree(d->misc.name);
 kfree(d);
}

/* Caller holds lock; revocation readback orders preceding synchronous DMA. */
static void packet_free(struct packet_dma *d)
{
 if (!d->rx && !d->tx && !d->batch && !d->tx_batch)
  return;
 writeq(0, d->bar + TX_ADDRESS);
 writeq(0, d->bar + RX_ADDRESS);
 if (d->batch)
  writeq(0, d->bar + BATCH_ADDRESS);
 if (d->tx_batch)
  writeq(0, d->bar + BATCH_TX_ADDRESS);
 readq(d->bar + FEATURES);
 if (d->rx)
  dma_free_coherent(&d->pdev->dev, PACKET_MAX, d->rx, d->rx_dma);
 if (d->tx)
  dma_free_coherent(&d->pdev->dev, PACKET_MAX, d->tx, d->tx_dma);
 if (d->batch)
  dma_free_coherent(&d->pdev->dev, BATCH_SIZE, d->batch, d->batch_dma);
 if (d->tx_batch)
  dma_free_coherent(&d->pdev->dev, BATCH_SIZE, d->tx_batch, d->tx_batch_dma);
 d->rx = d->tx = d->batch = d->tx_batch = NULL;
}

static int packet_open(struct inode *inode, struct file *file)
{
 struct packet_dma *d = container_of(file->private_data, struct packet_dma, misc);
 int ret = 0;
 mutex_lock(&d->lock);
 if (d->dead) { ret = -ENODEV; goto out; }
 if (d->opened) { ret = -EBUSY; goto out; }
 d->rx = dma_alloc_coherent(&d->pdev->dev, PACKET_MAX, &d->rx_dma, GFP_KERNEL);
 d->tx = dma_alloc_coherent(&d->pdev->dev, PACKET_MAX, &d->tx_dma, GFP_KERNEL);
 if (!d->rx || !d->tx) { packet_free(d); ret = -ENOMEM; goto out; }
 if (readq(d->bar + FEATURES) & 2) {
  d->batch = dma_alloc_coherent(&d->pdev->dev, BATCH_SIZE, &d->batch_dma, GFP_KERNEL);
  if (!d->batch) { packet_free(d); ret = -ENOMEM; goto out; }
  writeq(d->batch_dma, d->bar + BATCH_ADDRESS);
 }
 if (readq(d->bar + FEATURES) & 4) {
  d->tx_batch = dma_alloc_coherent(&d->pdev->dev, BATCH_SIZE, &d->tx_batch_dma, GFP_KERNEL);
  if (!d->tx_batch) { packet_free(d); ret = -ENOMEM; goto out; }
  writeq(d->tx_batch_dma, d->bar + BATCH_TX_ADDRESS);
 }
 writeq(d->tx_dma, d->bar + TX_ADDRESS);
 writeq(d->rx_dma, d->bar + RX_ADDRESS);
 readq(d->bar + FEATURES);
 d->opened = true;
 kref_get(&d->refs);
 file->private_data = d;
out:
 mutex_unlock(&d->lock);
 return ret;
}

static int packet_release(struct inode *inode, struct file *file)
{
 struct packet_dma *d = file->private_data;
 mutex_lock(&d->lock);
 if (!d->dead)
  packet_free(d);
 d->opened = false;
 mutex_unlock(&d->lock);
 kref_put(&d->refs, packet_destroy);
 return 0;
}

static ssize_t packet_read(struct file *file, char __user *buf, size_t len, loff_t *off)
{
 struct packet_dma *d = file->private_data;
 ssize_t ret = len;
 if (len != BATCH_SIZE && (len < 14 || len > PACKET_MAX)) return -EMSGSIZE;
 mutex_lock(&d->lock);
 if (d->dead) { ret = -ENODEV; goto out; }
 if (len == BATCH_SIZE) {
  u64 size;
  if (!d->batch) { ret = -EOPNOTSUPP; goto out; }
  writeq(1, d->bar + BATCH_FETCH);
  size = readq(d->bar + BATCH_RESULT);
  if (size < 8 || size > BATCH_SIZE) { ret = -EIO; goto out; }
  dma_rmb();
  ret = copy_to_user(buf, d->batch, size) ? -EFAULT : size;
  goto out;
 }
 if (readq(d->bar + RX_LENGTH) != len) { ret = -EMSGSIZE; goto out; }
 writeq(1, d->bar + RX_FETCH);
 if (readq(d->bar + RX_RESULT) != 1) { ret = -EIO; goto out; }
 dma_rmb();
 if (copy_to_user(buf, d->rx, len)) ret = -EFAULT;
out:
 mutex_unlock(&d->lock);
 return ret;
}

static ssize_t packet_write(struct file *file, const char __user *buf, size_t len, loff_t *off)
{
 struct packet_dma *d = file->private_data;
 ssize_t ret = len;
 if (len != BATCH_SIZE && (len < 14 || len > PACKET_MAX)) return -EMSGSIZE;
 mutex_lock(&d->lock);
 if (d->dead) { ret = -ENODEV; goto out; }
 if (len == BATCH_SIZE && !d->tx_batch) { ret = -EOPNOTSUPP; goto out; }
 if (copy_from_user(len == BATCH_SIZE ? d->tx_batch : d->tx, buf, len)) { ret = -EFAULT; goto out; }
 dma_wmb();
out:
 mutex_unlock(&d->lock);
 return ret;
}

static const struct file_operations packet_fops = {
 .owner = THIS_MODULE, .open = packet_open, .release = packet_release,
 .read = packet_read, .write = packet_write, .llseek = no_llseek,
};

static irqreturn_t packet_irq(int irq, struct uio_info *info)
{
 struct packet_dma *d = info->priv;
 return pci_check_and_mask_intx(d->pdev) ? IRQ_HANDLED : IRQ_NONE;
}

static int packet_probe(struct pci_dev *pdev, const struct pci_device_id *id)
{
 struct packet_dma *d;
 int ret;
 ret = pci_enable_device(pdev);
 if (ret) return ret;
 ret = pci_request_regions(pdev, "mlx5_packet_dma");
 if (ret) goto disable;
 d = kzalloc(sizeof(*d), GFP_KERNEL);
 if (!d) { ret = -ENOMEM; goto regions; }
 d->pdev = pci_dev_get(pdev);
 mutex_init(&d->lock);
 kref_init(&d->refs);
 d->bar = pci_iomap(pdev, PACKET_BAR, 0);
 if (!d->bar) { ret = -ENOMEM; goto destroy; }
 if (!(readq(d->bar + FEATURES) & 1)) { ret = -ENODEV; goto unmap; }
 if (!pdev->irq || !pci_intx_mask_supported(pdev)) { ret = -ENODEV; goto unmap; }
 ret = dma_set_mask_and_coherent(&pdev->dev, DMA_BIT_MASK(64));
 if (ret) goto unmap;
 pci_set_master(pdev);
 d->misc.minor = MISC_DYNAMIC_MINOR;
 d->misc.name = kasprintf(GFP_KERNEL, "mlx5-packet-%s", pci_name(pdev));
 if (!d->misc.name) { ret = -ENOMEM; goto master; }
 d->misc.fops = &packet_fops;
 d->misc.parent = &pdev->dev;
 d->misc.mode = 0600;
 d->uio.name = "mlx5_packet_dma";
 d->uio.version = "1";
 d->uio.irq = pdev->irq;
 d->uio.irq_flags = IRQF_SHARED;
 d->uio.handler = packet_irq;
 d->uio.priv = d;
 ret = uio_register_device(&pdev->dev, &d->uio);
 if (ret) goto master;
 ret = misc_register(&d->misc);
 if (ret) goto uio;
 pci_set_drvdata(pdev, d);
 return 0;
uio:
 uio_unregister_device(&d->uio);
master:
 pci_clear_master(pdev);
unmap:
 pci_iounmap(pdev, d->bar);
destroy:
 kref_put(&d->refs, packet_destroy);
regions:
 pci_release_regions(pdev);
disable:
 pci_disable_device(pdev);
 return ret;
}

static void packet_remove(struct pci_dev *pdev)
{
 struct packet_dma *d = pci_get_drvdata(pdev);
 misc_deregister(&d->misc);
 uio_unregister_device(&d->uio);
 mutex_lock(&d->lock);
 packet_free(d);
 d->dead = true;
 pci_clear_master(pdev);
 pci_iounmap(pdev, d->bar);
 mutex_unlock(&d->lock);
 pci_release_regions(pdev);
 pci_disable_device(pdev);
 kref_put(&d->refs, packet_destroy);
}

static const struct pci_device_id packet_ids[] = {
 { PCI_DEVICE(0x1234, 0x11f2) }, { 0 }
};
MODULE_DEVICE_TABLE(pci, packet_ids);
static struct pci_driver packet_driver = {
 .name = "mlx5_packet_dma", .id_table = packet_ids,
 .probe = packet_probe, .remove = packet_remove,
};
module_pci_driver(packet_driver);
MODULE_LICENSE("GPL");
MODULE_DESCRIPTION("Coherent packet buffers and UIO interrupt for vm mlx5 server");
