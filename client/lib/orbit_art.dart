import 'dart:math' as math;
import 'package:flutter/material.dart';

class OrbitArt extends StatelessWidget {
  const OrbitArt({super.key,required this.online});
  final bool online;
  @override
  Widget build(BuildContext context) => RepaintBoundary(child:CustomPaint(painter:_OrbitalPainter(online),size:Size.infinite));
}

class _OrbitalPainter extends CustomPainter {
  const _OrbitalPainter(this.online);
  final bool online;
  @override
  void paint(Canvas canvas,Size size) {
    final center=Offset(size.width/2,size.height*.48);
    final color=online?const Color(0xff77ecd2):const Color(0xffb0cbff);
    final p=Paint()..color=color.withValues(alpha:.11)..strokeWidth=1;
    for(double x=1;x<size.width;x+=23) { for(double y=1;y<size.height;y+=23) {
      final opacity=(1-(Offset(x,y)-center).distance/(size.longestSide*.77)).clamp(0.0,1.0);
      if(opacity>0) {p.color=color.withValues(alpha:opacity.toDouble()*.26);canvas.drawCircle(Offset(x,y),.7,p);}
    }}
    final scale=math.min(size.width/420,1.0);
    p.style=PaintingStyle.stroke;
    for(final oval in [(88.0,49.0,-.37),(112.0,59.0,.31),(139.0,73.0,-.4),(161.0,91.0,.24)]) {
      p.color=color.withValues(alpha:oval.$1 == 88 ? .31 : .18);
      canvas.save();canvas.translate(center.dx,center.dy);canvas.rotate(oval.$3);
      canvas.drawOval(Rect.fromCenter(center:Offset.zero,width:oval.$1*2*scale,height:oval.$2*2*scale),p);canvas.restore();
    }
    p.style=PaintingStyle.fill;
    for(final v in [(-109.0,17.0),(89.0,42.0),(48.0,-53.0),(-36.0,62.0)]) {p.color=color.withValues(alpha:.7);canvas.drawCircle(center+Offset(v.$1*scale,v.$2*scale),2.2,p);}
  }
  @override
  bool shouldRepaint(_OrbitalPainter old) => old.online!=online;
}

class OrbitClock extends StatefulWidget {
  const OrbitClock({super.key,required this.since});
  final int since;
  @override
  State<OrbitClock> createState()=>_OrbitClockState();
}
class _OrbitClockState extends State<OrbitClock> {
  late Stream<int> time;
  @override
  void initState(){super.initState();time=Stream.periodic(const Duration(seconds:1),(_)=>DateTime.now().millisecondsSinceEpoch);}
  @override
  Widget build(BuildContext context)=>StreamBuilder<int>(stream:time,builder:(context,snapshot){
    final secs=math.max(0,((snapshot.data??DateTime.now().millisecondsSinceEpoch)-widget.since)~/1000);
    return Text([secs~/3600,secs~/60%60,secs%60].map((n)=>n.toString().padLeft(2,'0')).join(':'),style:const TextStyle(color:Color(0xffb7e8e4),fontSize:13,fontWeight:FontWeight.w700));
  });
}
