import 'dart:typed_data';
import 'package:image/image.dart' as im;
import 'package:zxing2/qrcode.dart';

String? _read(int width, int height, Int32List pixels) {
  final source = RGBLuminanceSource(width, height, pixels);
  try { return QRCodeReader().decode(BinaryBitmap(HybridBinarizer(source))).text; }
  catch (_) { return null; }
}

String decodeQr(Uint8List bytes) {
  final decoder = im.findDecoderForData(bytes);
  final info = decoder?.startDecode(bytes);
  if (info == null || info.width * info.height > 18000000) {
    throw const FormatException('Не удалось открыть изображение QR.');
  }
  final image = decoder!.decodeFrame(0);
  if (image == null) throw const FormatException('Не удалось открыть изображение QR.');
  final resized = image.width > 1400 || image.height > 1400
      ? im.copyResize(image, width: image.width >= image.height ? 1400 : null, height: image.height > image.width ? 1400 : null)
      : image;
  final w = resized.width, h = resized.height;
  final pixels = Int32List(w*h);
  var left=w, right=-1, top=h, bottom=-1;
  for (final p in resized) {
    final int rgb = p.aNormalized<.4 ? 0xffffff : (p.r.toInt() << 16) | (p.g.toInt() << 8) | p.b.toInt();
    pixels[p.y*w+p.x] = rgb;
    if (p.aNormalized>=.4 && p.luminanceNormalized < .48) {
      if (p.x<left) left=p.x;
      if (p.x>right) right=p.x;
      if (p.y<top) top=p.y;
      if (p.y>bottom) bottom=p.y;
    }
  }
  final standard=_read(w,h,pixels);
  if (standard!=null) return standard;
  // Dotted/rounded QR screenshots break normal finder runs. For a square,
  // upright code, sample module centers and reconstruct regular dark squares.
  final bw=right-left+1,bh=bottom-top+1;
  if (bw>=60 && bh>=60 && (bw-bh).abs()*10 <= bw) {
    for(var n=21;n<=97;n+=4) {
      bool sample(int x,int y) {
        final px=left+((x+.5)*bw/n).floor(),py=top+((y+.5)*bh/n).floor();
        final rgb=pixels[py*w+px];
        return ((rgb>>16)&255)+((rgb>>8)&255)+(rgb&255)<370;
      }
      var mismatches=0;
      for(final (ox,oy) in [(0,0),(n-7,0),(0,n-7)]) {
        for(var y=0;y<7;y++) { for(var x=0;x<7;x++) {
          final expected=x==0 || x==6 || y==0 || y==6 || (x>=2&&x<=4&&y>=2&&y<=4);
          if(sample(ox+x,oy+y)!=expected) mismatches++;
        }}
      }
      if(mismatches>16) continue;
      final side=(n+8)*4;
      final clean=Int32List(side*side)..fillRange(0,side*side,0xffffff);
      for(var y=0;y<n;y++) { for(var x=0;x<n;x++) {
        if(!sample(x,y)) continue;
        for(var dy=0;dy<4;dy++) {
          final start=((y+4)*4+dy)*side+(x+4)*4;
          clean.fillRange(start,start+4,0);
        }
      }}
      final result=_read(side,side,clean);
      if(result!=null) return result;
    }
  }
  throw const FormatException('QR не распознан. Попробуйте чёткое изображение или вставьте ссылку.');
}
