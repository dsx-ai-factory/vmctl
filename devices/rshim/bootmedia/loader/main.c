// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
// Minimal ARM64 UEFI application. ABI layouts follow the UEFI specification;
// see README.md for references. It loads a Linux EFI kernel and bounded ASCII
// command line from its own media. It neither interprets nor executes host data.
typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned int u32;
typedef unsigned long long u64;
typedef u64 status;
typedef struct { u32 a; u16 b,c; u8 d[8]; } guid;
typedef struct { u8 header[24]; void *fn[44]; } boot_services;
typedef struct {
 u8 header[24]; void *vendor; u32 revision; void *in_handle,*in;
 void *out_handle,*out,*err_handle,*err,*runtime; boot_services *boot;
} system_table;
typedef struct {
 u32 revision; void *parent,*system,*device,*path,*reserved;
 u32 options_size; void *options,*base; u64 size; u32 code_type,data_type; void *unload;
} loaded_image;
typedef struct file file;
struct file {
 u64 revision;
 status (*open)(file *,file **,u16 *,u64,u64);
 status (*close)(file *);
 void *delete;
 status (*read)(file *,u64 *,void *);
 void *write,*get_position;
 status (*set_position)(file *,u64);
 status (*get_info)(file *,guid *,u64 *,void *);
};
typedef struct {u64 revision;status (*open_volume)(void *,file **);} filesystem;
static guid image_guid={0x5b1b31a1,0x9562,0x11d2,{0x8e,0x3f,0x00,0xa0,0xc9,0x69,0x72,0x3b}};
static guid fs_guid={0x964e5b22,0x6459,0x11d2,{0x8e,0x39,0x00,0xa0,0xc9,0x69,0x72,0x3b}};
static guid path_guid={0x09576e91,0x6d3f,0x11d2,{0x8e,0x39,0x00,0xa0,0xc9,0x69,0x72,0x3b}};
static guid info_guid={0x09576e92,0x6d3f,0x11d2,{0x8e,0x39,0x00,0xa0,0xc9,0x69,0x72,0x3b}};
static guid load2_guid={0x4006c0c1,0xfcb3,0x403e,{0x99,0x6d,0x4a,0x6c,0x87,0x24,0xe0,0x6d}};
// Vendor media device path carrying LINUX_EFI_INITRD_MEDIA_GUID, then End.
static u8 initrd_path[]={4,3,20,0,0x27,0xe4,0x68,0x55,0xfc,0x68,0x3d,0x4f,
 0xac,0x74,0xca,0x55,0x52,0x31,0xcc,0x68,0x7f,0xff,4,0};
static u8 path_buffer[4096];
static u8 ascii[4096];
static u16 options[4096];
static u16 kernel_name[]={'\\','L','I','N','U','X','.','E','F','I',0};
static u16 cmdline_name[]={'\\','C','M','D','L','I','N','E',0};
static u16 initrd_name[]={'\\','I','N','I','T','R','D',0};
static const status invalid=0x8000000000000002ULL;
static const status too_small=0x8000000000000005ULL;
static const status io_error=0x8000000000000007ULL;
static const char *stage="initialization";
static file *initrd_file;
static u64 initrd_size;
typedef struct load2 load2;
struct load2 { status (*load)(load2 *,u8 *,u8,u64 *,void *); };

// Some firmware block drivers reject the large single read issued by the
// ARM64 EFI stub's command-line loader. The standard LoadFile2 handoff lets
// the kernel allocate its buffer while we read the file in bounded chunks.
static status load_initrd(load2 *self,u8 *path,u8 policy,u64 *size,void *buffer) {
 (void)self;
 if(!size||!path||policy||path[0]!=0x7f||path[1]!=0xff||path[2]!=4||path[3])return invalid;
 if(!buffer||*size<initrd_size){*size=initrd_size;return too_small;}
 status err=initrd_file->set_position(initrd_file,0);if(err)return err;
 u64 copied=0;
 while(copied<initrd_size){
  u64 chunk=initrd_size-copied;if(chunk>(1ULL<<20))chunk=1ULL<<20;
  u64 requested=chunk;
  err=initrd_file->read(initrd_file,&chunk,(u8 *)buffer+copied);if(err)return err;
  if(!chunk||chunk>requested)return io_error;
  copied+=chunk;
 }
 *size=copied;return 0;
}
static load2 initrd_protocol={load_initrd};

static status install_initrd(system_table *sys,filesystem *fs,void **handle) {
 file *root=0;
 status err=fs->open_volume(fs,&root);if(err)return err;
 err=root->open(root,&initrd_file,initrd_name,1,0);
 status close_err=root->close(root);if(err)return err;
 if(close_err){status e=initrd_file->close(initrd_file);initrd_file=0;return e?e:close_err;}
 u64 info[128],count=sizeof(info);
 err=initrd_file->get_info(initrd_file,&info_guid,&count,info);if(err)return err;
 if(count<80||!info[1]||info[1]>(2ULL<<30))return invalid;
 initrd_size=info[1];
 status (*install)(void **,guid *,u32,void *)=(void *)sys->boot->fn[13];
 err=install(handle,&path_guid,0,initrd_path);if(err)return err;
 return install(handle,&load2_guid,0,&initrd_protocol);
}

static status run(void *handle,system_table *sys) {
 status (*protocol)(void *,guid *,void **)=(void *)sys->boot->fn[16];
 status (*load)(u8,void *,void *,void *,u64,void **)=(void *)sys->boot->fn[22];
 status (*start)(void *,u64 *,u16 **)=(void *)sys->boot->fn[23];
 loaded_image *image=0,*kernel=0;
 filesystem *fs=0; file *root=0,*command=0;
 void *kernel_handle=0;u8 *device_path=0;
 stage="loaded image protocol";
 status err=protocol(handle,&image_guid,(void **)&image);if(err)return err;
 stage="media filesystem";
 err=protocol(image->device,&fs_guid,(void **)&fs);if(err)return err;
 err=fs->open_volume(fs,&root);if(err)return err;
 stage="command line";
 err=root->open(root,&command,cmdline_name,1,0);
 status close_err=root->close(root);if(err)return err;if(close_err){status e=command->close(command);return e?e:close_err;}
 u64 count=sizeof(ascii);
 err=command->read(command,&count,ascii);close_err=command->close(command);
 if(err)return err;
 if(close_err)return close_err;
 if(!count||count>=sizeof(ascii))return invalid;
 for(u64 i=0;i<count;i++){if(ascii[i]<32||ascii[i]>126)return invalid;options[i]=ascii[i];}
 options[count]=0;
 stage="media device path";
 err=protocol(image->device,&path_guid,(void **)&device_path);if(err)return err;
 u64 prefix=0;
 while(prefix+4<=sizeof(path_buffer)){
  u8 *node=device_path+prefix;u64 length=node[2]+((u64)node[3]<<8);
  if(length<4||prefix+length>sizeof(path_buffer))return invalid;
  if(node[0]==0x7f){if(node[1]!=0xff||length!=4)return invalid;break;}
  prefix+=length;
 }
 u64 name_bytes=sizeof(kernel_name),node_bytes=4+name_bytes;
 if(prefix+node_bytes+4>sizeof(path_buffer))return invalid;
 for(u64 i=0;i<prefix;i++)path_buffer[i]=device_path[i];
 path_buffer[prefix]=4;path_buffer[prefix+1]=4;path_buffer[prefix+2]=(u8)node_bytes;path_buffer[prefix+3]=(u8)(node_bytes>>8);
 for(u64 i=0;i<name_bytes;i++)path_buffer[prefix+4+i]=((u8 *)kernel_name)[i];
 prefix+=node_bytes;
 path_buffer[prefix]=0x7f;path_buffer[prefix+1]=0xff;path_buffer[prefix+2]=4;path_buffer[prefix+3]=0;
 stage="Linux EFI image";
 err=load(0,handle,path_buffer,0,0,&kernel_handle);if(err)return err;
 err=protocol(kernel_handle,&image_guid,(void **)&kernel);if(err)return err;
 kernel->options=options;kernel->options_size=(u32)((count+1)*sizeof(u16));
 stage="initramfs protocol";
 void *initrd_handle=0;
 err=install_initrd(sys,fs,&initrd_handle);
 if(!err){
 stage="Linux execution";
  err=start(kernel_handle,0,0);
 }
 // On successful handoff Linux exits boot services and never returns here.
 // If it returns, remove callbacks before this application's image unloads.
 status (*uninstall)(void *,guid *,void *)=(void *)sys->boot->fn[15];
 if(initrd_handle){
  status e=uninstall(initrd_handle,&load2_guid,&initrd_protocol);
  if(e&&e!=0x800000000000000eULL)err=e;
  e=uninstall(initrd_handle,&path_guid,initrd_path);if(e)err=e;
 }
 if(initrd_file){status e=initrd_file->close(initrd_file);initrd_file=0;if(e)err=e;}
 return err;
}
status efi_main(void *handle,system_table *sys){
 status err=run(handle,sys);
 if(err&&sys->out){
  u16 message[160];u64 n=0;const char *prefix="RShim boot adapter: ";
  while(*prefix)message[n++]=(u16)*prefix++;
  const char *at=stage;while(*at&&n<110)message[n++]=(u16)*at++;
  message[n++]=' ';message[n++]='0';message[n++]='x';
  const char hex[]="0123456789abcdef";
  for(int i=15;i>=0;i--)message[n++]=(u16)hex[(err>>(4*i))&15];
  message[n++]='\r';message[n++]='\n';message[n]=0;
  status (*output)(void *,u16 *)=((void **)sys->out)[1];
  status output_err=output(sys->out,message);if(output_err)return output_err;
 }
 return err;
}
